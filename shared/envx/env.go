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

// Package envx reads Cheetah environment variables and falls back to the
// historical WOODPECKER_* names when the CHEETAH_* variable is unset.
package envx

import (
	"errors"
	"os"
	"strings"
)

const (
	prefix       = "CHEETAH_"
	legacyPrefix = "WOODPECKER_"
)

// Legacy returns the WOODPECKER_* name for a CHEETAH_* key.
// It returns an empty string when key is not a Cheetah variable.
func Legacy(key string) string {
	if !strings.HasPrefix(key, prefix) {
		return ""
	}
	return legacyPrefix + strings.TrimPrefix(key, prefix)
}

// Lookup returns the value of key. When key is unset and it is a CHEETAH_*
// variable, the matching WOODPECKER_* variable is consulted.
// A CHEETAH_* variable that is set, including set to empty, takes precedence.
func Lookup(key string) (string, bool) {
	if v, ok := os.LookupEnv(key); ok {
		return v, true
	}
	legacy := Legacy(key)
	if legacy == "" {
		return "", false
	}
	return os.LookupEnv(legacy)
}

// Get returns the value of key, or empty when it is unset.
// See Lookup for legacy WOODPECKER_* fallback behavior.
func Get(key string) string {
	v, _ := Lookup(key)
	return v
}

// Unset removes key and, when key is a CHEETAH_* variable, the matching
// WOODPECKER_* variable so a legacy value cannot leak into child processes.
func Unset(key string) error {
	err := os.Unsetenv(key)
	legacy := Legacy(key)
	if legacy == "" {
		return err
	}
	return errors.Join(err, os.Unsetenv(legacy))
}
