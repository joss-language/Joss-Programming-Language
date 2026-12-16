package nativeleaf

import "fmt"

// Blocks contain no addresses or target-specific relocations.
func parseBlocks(lines *[]string, read func() (uint64, error)) (map[string]string, error) {
	count, err := read()
	if err != nil || count == 0 || count > 256 {
		return nil, fmt.Errorf("invalid native block count")
	}
	result := make(map[string]string, count)
	for i := uint64(0); i < count; i++ {
		if len(*lines) == 0 {
			return nil, fmt.Errorf("missing native block name")
		}
		name := (*lines)[0]
		*lines = (*lines)[1:]
		size, err := read()
		if err != nil || size == 0 || size > 4096 || name == "" || result[name] != "" {
			return nil, fmt.Errorf("invalid native block %q", name)
		}
		data := make([]byte, size)
		for j := range data {
			v, err := read()
			if err != nil || v > 255 {
				return nil, fmt.Errorf("invalid byte %d in %s", j, name)
			}
			data[j] = byte(v)
		}
		result[name] = string(data)
	}
	return result, nil
}

func Block(name string) (string, error) {
	table, err := load()
	if err != nil {
		return "", err
	}
	data, ok := table.blocks[name]
	if !ok {
		return "", fmt.Errorf("unknown Joss block %q", name)
	}
	return data, nil
}
