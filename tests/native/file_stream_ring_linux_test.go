package native_test

import (
	"encoding/binary"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestNativeLinuxFileStreamPendingCancel(t *testing.T) {
	page := os.Getpagesize()
	memory, err := unix.Mmap(-1, 0, 2*page, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANONYMOUS)
	if err != nil {
		t.Fatal(err)
	}
	var params [120]byte
	binary.LittleEndian.PutUint32(params[8:], 1<<14) // IORING_SETUP_NO_MMAP
	binary.LittleEndian.PutUint64(params[72:], uint64(uintptr(unsafe.Pointer(&memory[0]))))
	binary.LittleEndian.PutUint64(params[112:], uint64(uintptr(unsafe.Pointer(&memory[page]))))
	fd, _, errno := unix.Syscall(unix.SYS_IO_URING_SETUP, 2, uintptr(unsafe.Pointer(&params[0])), 0)
	if errno == 0 {
		if err := unix.Close(int(fd)); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Munmap(memory); err != nil {
		t.Fatal(err)
	}
	switch errno {
	case unix.EINVAL, unix.ENOSYS, unix.EPERM, unix.EOPNOTSUPP:
		t.Skipf("kernel does not allow caller-mapped io_uring: %v", errno)
	case 0:
	default:
		t.Fatalf("io_uring setup: %v", errno)
	}
	const source = `
var $stream = FileStream::open("stream.fifo", "r")
var $task = async { return $stream->read(4) }
int $attempts = 0
int $parked = 0
while ($parked == 0 && $attempts < 5000) {
    $parked = intval(Memory::gcStats()["parked_threads"])
    usleep(1000)
    $attempts = $attempts + 1
}
guard ($parked > 0) : { throw "file reader did not wait" }
cancel($task)
bool $cancelled = false
try {
    await($task)
} catch ($failure) {
    $cancelled = strval($failure) === "ExecutionCancelled: task cancelled"
}
guard ($cancelled) : { throw "file reader did not report cancellation" }
print("cancelled")
print($stream->read(4) === "data")
$stream->close()
`
	runNativeFileStreamFIFO(t, source, "cancelled")
}
