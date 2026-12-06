package serviceauth

import "testing"

func TestLocalTokenPersists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	one, err := LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	two, err := LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(one) != 64 || one != two {
		t.Fatalf("token was not reused")
	}
}
