// Copyright 2026 Woodpecker Authors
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

package main

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/envx"
)

func TestNewAppHasDecodeBase64Command(t *testing.T) {
	for _, command := range newApp().Commands {
		if command.Name == "decode-base64" {
			assert.True(t, command.Hidden)
			return
		}
	}

	t.Fatal("decode-base64 command not found")
}

func TestNewAppRunsDecodeBase64WithoutConfig(t *testing.T) {
	if envx.Get("CHEETAH_DECODE_BASE64_HELPER") == "1" {
		err := newApp().Run(t.Context(), []string{"cheetah-cli", "decode-base64", "KyBlY2hvIGhpCg=="})
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestNewAppRunsDecodeBase64WithoutConfig$")
	command.Env = append(
		os.Environ(),
		"CHEETAH_DECODE_BASE64_HELPER=1",
		"CHEETAH_DISABLE_UPDATE_CHECK=true",
		"XDG_CONFIG_HOME="+t.TempDir(),
	)
	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))
	assert.Equal(t, "+ echo hi\n", string(output))
}

func TestNewAppRunsSelectiveWithoutConfig(t *testing.T) {
	if os.Getenv("CHEETAH_TEST_SELECTIVE_COMMAND") == "1" {
		err := newApp().Run(t.Context(), []string{"cheetah-cli", "selective", "--full"})
		if err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}

	command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestNewAppRunsSelectiveWithoutConfig$")
	command.Env = append(os.Environ(),
		"CHEETAH_TEST_SELECTIVE_COMMAND=1",
		"CHEETAH_DISABLE_UPDATE_CHECK=false",
		"CHEETAH_CONFIG=",
		"CHEETAH_SERVER=",
		"CHEETAH_TOKEN=",
		"XDG_CONFIG_HOME="+t.TempDir(),
	)
	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))
	assert.Equal(t, "./...\n", string(output))
}
