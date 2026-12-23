package native_test

import "testing"

func TestPhase52EnvironmentAndTimer(t *testing.T) {
	t.Setenv("JOSS_PHASE52_SAMPLE", "datos/niño")
	t.Setenv("JOSS_PHASE52_SAMPLE_EXT", "wrong")
	t.Setenv("JOSS_PHASE52_EMPTY", "")
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), `
string $sample = env("JOSS_PHASE52_SAMPLE", "missing")
usleep(500)
sleep(0.001)
print(env("JOSS_PHASE52_EMPTY", "fallback"))
print($sample)
print(env("JOSS_PHASE52_SAMPLE_EXT", "missing"))
`, "fallback datos/niño wrong")
}
