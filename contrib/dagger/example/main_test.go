package main

import "testing"

func TestGreeting(t *testing.T) {
	if got, want := greeting("Dagger"), "Hello, Dagger!"; got != want {
		t.Errorf("greeting(%q) = %q, want %q", "Dagger", got, want)
	}
}
