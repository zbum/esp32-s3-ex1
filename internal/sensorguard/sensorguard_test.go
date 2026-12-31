package sensorguard

import "testing"

func TestBadTriggersThenBacksOff(t *testing.T) {
	var g Guard
	var fired []int
	for i := 1; i <= 140; i++ {
		if g.Bad() {
			fired = append(fired, i)
		}
	}
	if len(fired) != 3 || fired[0] != 10 || fired[1] != 70 || fired[2] != 130 {
		t.Fatalf("recoveries at %v, want [10 70 130]", fired)
	}
	g.Good()
	for i := 1; i < failLimit; i++ {
		if g.Bad() {
			t.Fatalf("recovery after only %d failures", i)
		}
	}
}

func TestFreshDetectsFrozenReading(t *testing.T) {
	var g Guard
	for i := 0; i < staleLimit; i++ {
		if !g.Fresh(42) {
			t.Fatalf("stale after %d repeats", i)
		}
	}
	for i := 0; i < 3; i++ {
		if g.Fresh(42) {
			t.Fatal("frozen reading reported as fresh")
		}
	}
	if !g.Fresh(43) {
		t.Fatal("a new value must be fresh again")
	}
}
