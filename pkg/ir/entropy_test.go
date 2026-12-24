package ir

import "testing"

func TestEntropyOwnerByTarget(t *testing.T) {
	for _, target := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"android", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"}} {
		t.Run(target[0]+"-"+target[1], func(t *testing.T) {
			p := NewProgram("entropy")
			result, err := LinkEntropy(p, target[0], target[1])
			if err != nil {
				t.Fatal(err)
			}
			osName := target[0]
			if osName == "android" {
				osName = "linux"
			}
			owner := result.Functions["__joss_csprng_fill"]
			if len(p.Functions) != 0 || len(result.Functions) != 1 || owner == nil || owner.SourceFile != entropySource(osName) {
				t.Fatal("unexpected entropy owner or modified input")
			}
			for _, name := range []string{"__joss_csprng_fill", "fn___joss_csprng_fill"} {
				p.Functions[name] = NewFunction(name, TypeI64)
				if _, err := LinkEntropy(p, target[0], target[1]); err == nil {
					t.Fatalf("accepted forged %s", name)
				}
				delete(p.Functions, name)
			}
		})
	}
}
