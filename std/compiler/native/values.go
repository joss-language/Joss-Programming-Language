package nativeleaf

import "fmt"

type wordKey struct{ operation, source, destination string }

func parseWordRules(lines *[]string, read func() (uint64, error)) (map[wordKey]int64, error) {
	if len(*lines) == 0 || (*lines)[0] != "words-v1" {
		return nil, fmt.Errorf("missing word rules")
	}
	*lines = (*lines)[1:]
	count, err := read()
	if err != nil || count == 0 || count > 256 || uint64(len(*lines)) < count*4 {
		return nil, fmt.Errorf("invalid word rule count")
	}
	rules := make(map[wordKey]int64, count)
	for range count {
		row := (*lines)[:3]
		*lines = (*lines)[3:]
		key := wordKey{row[0], row[1], row[2]}
		tag, err := read()
		if err != nil || key.source == "" || key.destination == "" || (key.operation != "cast" && key.operation != "box") || (key.operation == "cast" && tag != 0) || tag > 10 || (tag > 5 && tag < 10) {
			return nil, fmt.Errorf("invalid word rule %v", key)
		}
		if _, ok := rules[key]; ok {
			return nil, fmt.Errorf("duplicate word rule %v", key)
		}
		rules[key] = int64(tag)
	}
	return rules, nil
}

// WordRule distinguishes an explicit zero (null) from an unsupported operation.
func WordRule(operation, source, destination string) (int64, error) {
	table, err := load()
	if err != nil {
		return 0, err
	}
	tag, ok := table.words[wordKey{operation, source, destination}]
	if !ok {
		return 0, fmt.Errorf("unsupported native %s from %s to %s", operation, source, destination)
	}
	return tag, nil
}
