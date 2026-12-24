package ir

import "testing"

func TestDesktopOwnersByMode(t *testing.T) {
	p := NewProgram("desktop")
	for _, windowsApp := range []bool{false, true} {
		linked, err := LinkDesktop(p, windowsApp)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Functions) != 0 {
			t.Fatal("desktop linking changed input")
		}
		expected := map[string]string{"__joss_desktop_unavailable": desktopUnavailableSource}
		if windowsApp {
			expected = map[string]string{"__joss_desktop_open": desktopSource, "__joss_desktop_watch": desktopSource, "__joss_desktop_find_window": desktopSource}
		}
		if len(linked.Functions) != len(expected) {
			t.Fatalf("wrong desktop owners: %v", linked.Functions)
		}
		for name, source := range expected {
			if f := linked.Functions[name]; f == nil || f.SourceFile != source {
				t.Fatalf("missing owner %s", name)
			}
			for _, forged := range []string{name, "fn_" + name} {
				p.Functions[forged] = NewFunction(forged, TypeI64)
				if _, err := LinkDesktop(p, windowsApp); err == nil {
					t.Fatalf("accepted forged %s", forged)
				}
				delete(p.Functions, forged)
			}
		}
	}
}
