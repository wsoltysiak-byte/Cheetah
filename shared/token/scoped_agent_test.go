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
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestScopedAgentBearer(t *testing.T) {
	raw := NewScopedAgentToken()
	assert.NotEqual(t, raw, NewScopedAgentToken())
	assert.NotEqual(t, raw, ScopedAgentTokenHash(raw))
	assert.Len(t, ScopedAgentTokenHash(raw), 64)

	tests := map[string]string{
		"Bearer " + raw: raw,
		"bearer " + raw: raw,
		"Bearer eyJ.a":  "",
		raw:             "",
		"":              "",
	}
	for header, want := range tests {
		req := httptest.NewRequest("GET", "/?access_token="+raw, nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		assert.Equal(t, want, ScopedAgentBearer(req), header)
	}
}
