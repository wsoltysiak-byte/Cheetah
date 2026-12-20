// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package token

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
)

// Scoped agent credentials are opaque and distinct from both personal JWTs
// and the credentials used by CI workers.
const scopedAgentPrefix = "cheetah_at_"

func NewScopedAgentToken() string {
	return scopedAgentPrefix + rand.Text()
}

func ScopedAgentTokenHash(raw string) string {
	hash := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(hash[:])
}

// ScopedAgentBearer recognizes scoped credentials only in Authorization headers.
func ScopedAgentBearer(r *http.Request) string {
	scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	value = strings.TrimSpace(value)
	if strings.EqualFold(scheme, "Bearer") && strings.HasPrefix(value, scopedAgentPrefix) {
		return value
	}
	return ""
}
