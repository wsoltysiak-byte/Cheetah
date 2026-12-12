// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package envx

import "testing"

func TestLookupPrefersCheetah(t *testing.T) {
	t.Setenv("CHEETAH_EXAMPLE", "new")
	t.Setenv("WOODPECKER_EXAMPLE", "old")

	got, ok := Lookup("CHEETAH_EXAMPLE")
	if !ok || got != "new" {
		t.Fatalf("Lookup() = %q, %v; want new, true", got, ok)
	}
}

func TestLookupFallsBackWhenUnset(t *testing.T) {
	t.Setenv("WOODPECKER_EXAMPLE", "old")

	got, ok := Lookup("CHEETAH_EXAMPLE")
	if !ok || got != "old" {
		t.Fatalf("Lookup() = %q, %v; want old, true", got, ok)
	}
}

func TestLookupEmptyCheetahBlocksLegacy(t *testing.T) {
	t.Setenv("CHEETAH_EXAMPLE", "")
	t.Setenv("WOODPECKER_EXAMPLE", "old")

	got, ok := Lookup("CHEETAH_EXAMPLE")
	if !ok || got != "" {
		t.Fatalf("Lookup() = %q, %v; want empty, true", got, ok)
	}
}

func TestUnsetClearsBoth(t *testing.T) {
	t.Setenv("CHEETAH_EXAMPLE", "new")
	t.Setenv("WOODPECKER_EXAMPLE", "old")

	if err := Unset("CHEETAH_EXAMPLE"); err != nil {
		t.Fatal(err)
	}
	if _, ok := Lookup("CHEETAH_EXAMPLE"); ok {
		t.Fatal("expected both names to be unset")
	}
}
