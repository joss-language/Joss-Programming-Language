package nativeleaf

import (
	"strconv"
	"strings"
	"testing"
)

func TestRejectInvalidCallTargets(t *testing.T) {
	for _, src := range []string{"calls-v1 1 direct x any - copy", "calls-v1 2 builtin x float - integer.toFloat builtin x any - fn_x", "calls-v1 2 direct x bool - float.truncate direct x any - fn_x", "calls-v1 2 runtime x float - copy runtime x any - fn_x", "", "calls-v1 0", "calls-v1 1 builtin x any", "calls-v1 1 any x any - fn_x", "calls-v1 1 builtin x bool - fn_x", "calls-v1 1 direct x any owner fn_other", "calls-v1 1 direct x any - missing", "calls-v1 2 direct x any - fn_x direct x any - fn_y"} {
		words := strings.Fields(src)
		_, err := parseCallTargets(&words, func() (uint64, error) {
			n, err := strconv.ParseUint(words[0], 10, 32)
			words = words[1:]
			return n, err
		})
		if err == nil {
			t.Errorf("accepted %q", src)
		}
	}
}
