package jit

import (
	"encoding/binary"
	"fmt"

	"golang.org/x/sys/windows"
)

var procFlushInstructionCache = windows.NewLazySystemDLL("kernel32.dll").NewProc("FlushInstructionCache")

type platformMapping struct {
	addr uintptr
}

func allocateMapping(size int) (platformMapping, error) {
	addr, err := windows.VirtualAlloc(0, uintptr(size), windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE)
	if err != nil {
		return platformMapping{}, fmt.Errorf("VirtualAlloc writable JIT image failed: %w", err)
	}
	return platformMapping{addr: addr}, nil
}

func (m platformMapping) write(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	var written uintptr
	if err := windows.WriteProcessMemory(windows.CurrentProcess(), m.addr, &data[0], uintptr(len(data)), &written); err != nil {
		return fmt.Errorf("WriteProcessMemory JIT image failed: %w", err)
	}
	if written != uintptr(len(data)) {
		return fmt.Errorf("incomplete JIT image write: %d of %d bytes", written, len(data))
	}
	return nil
}

func (m platformMapping) writeUint64(offset int, value uint64) error {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], value)
	var written uintptr
	if err := windows.WriteProcessMemory(windows.CurrentProcess(), m.addr+uintptr(offset), &buf[0], 8, &written); err != nil {
		return fmt.Errorf("WriteProcessMemory JIT data failed: %w", err)
	}
	if written != 8 {
		return fmt.Errorf("incomplete JIT data write: %d bytes", written)
	}
	return nil
}

func (m platformMapping) readUint64(offset int) (uint64, error) {
	var buf [8]byte
	var read uintptr
	if err := windows.ReadProcessMemory(windows.CurrentProcess(), m.addr+uintptr(offset), &buf[0], 8, &read); err != nil {
		return 0, fmt.Errorf("ReadProcessMemory JIT data failed: %w", err)
	}
	if read != 8 {
		return 0, fmt.Errorf("incomplete JIT data read: %d bytes", read)
	}
	return binary.LittleEndian.Uint64(buf[:]), nil
}

func (m platformMapping) publish(codeSize, textEnd, dataOffset int) error {
	var oldProtect uint32
	if dataOffset > textEnd {
		if err := windows.VirtualProtect(m.addr+uintptr(textEnd), uintptr(dataOffset-textEnd), windows.PAGE_READONLY, &oldProtect); err != nil {
			return fmt.Errorf("VirtualProtect JIT constants failed: %w", err)
		}
	}
	if err := windows.VirtualProtect(m.addr, uintptr(textEnd), windows.PAGE_EXECUTE_READ, &oldProtect); err != nil {
		return fmt.Errorf("VirtualProtect JIT text RX failed: %w", err)
	}
	flushed, _, err := procFlushInstructionCache.Call(uintptr(windows.CurrentProcess()), m.addr, uintptr(codeSize))
	if flushed == 0 {
		return fmt.Errorf("FlushInstructionCache failed: %w", err)
	}
	return nil
}

func (m platformMapping) free() error {
	if err := windows.VirtualFree(m.addr, 0, windows.MEM_RELEASE); err != nil {
		return fmt.Errorf("VirtualFree JIT image failed: %w", err)
	}
	return nil
}
