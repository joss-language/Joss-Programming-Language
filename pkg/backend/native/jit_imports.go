package native

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/jit"
)

// Each image owns one loader reference per library, including the cached
// compiler image. A second image may get the same handle but owns its own ref.
type jossJITImage struct {
	*jit.ExecutableBlock
	freeMu    sync.Mutex
	libraries []jitLibrary
}

type jitLibrary struct {
	name   string
	handle uintptr
}

// bindImports fills only the slots assigned by the Joss linker. Record each
// successful open before looking up even the first symbol, so the publisher
// can unwind a partially bound image through the normal Free path.
func (image *jossJITImage) bindImports(data []byte, imports []JossBackendImport) error {
	handles := make(map[string]uintptr)
	for _, imp := range imports {
		key := jitLibraryKey(imp.Library)
		handle, ok := handles[key]
		if !ok {
			var err error
			handle, err = openJITLibrary(imp.Library)
			if err != nil {
				return fmt.Errorf("JOSS-JIT-IMAGE-007: load %s::%s: %w", imp.Library, imp.Symbol, err)
			}
			if handle == 0 {
				return fmt.Errorf("JOSS-JIT-IMAGE-007: null handle for %s::%s", imp.Library, imp.Symbol)
			}
			image.libraries = append(image.libraries, jitLibrary{imp.Library, handle})
			handles[key] = handle
		}
		addr, err := lookupJITSymbol(handle, imp.Symbol)
		if err != nil {
			return fmt.Errorf("JOSS-JIT-IMAGE-007: resolve %s::%s: %w", imp.Library, imp.Symbol, err)
		}
		if addr == 0 {
			return fmt.Errorf("JOSS-JIT-IMAGE-007: unresolved %s::%s", imp.Library, imp.Symbol)
		}
		binary.LittleEndian.PutUint64(data[imp.DataSlotOffset:], uint64(addr))
	}
	return nil
}

// Free first prevents new entries and waits for all WithEntry calls to
// return. Only then is it safe to unload code reachable through the slots.
func (image *jossJITImage) Free() error {
	image.freeMu.Lock()
	defer image.freeMu.Unlock()
	err := image.ExecutableBlock.Free()
	for i := len(image.libraries) - 1; i >= 0; i-- {
		lib := image.libraries[i]
		if closeErr := closeJITLibrary(lib.handle); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("JOSS-JIT-IMAGE-010: unload %s: %w", lib.name, closeErr))
		}
	}
	image.libraries = nil
	return err
}
