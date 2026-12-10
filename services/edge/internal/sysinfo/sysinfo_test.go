package sysinfo

import "testing"

func TestParseChrony(t *testing.T) {
	line := "A29FC87B,162.159.200.123,3,1765360000.123,0.000011,-0.012345678,0.000210,-9.513,0.001,0.010,0.012,0.0003,64.2,Normal\n"
	if ms, ok := parseChrony(line); !ok || ms != -12 {
		t.Fatalf("got %d %v", ms, ok)
	}
	if _, ok := parseChrony("garbage"); ok {
		t.Fatal("garbage parsed")
	}
}

func TestDiskFree(t *testing.T) {
	if DiskFreeMB(t.TempDir()) <= 0 {
		t.Fatal("no free space reported")
	}
}
