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

package config_test

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	forge_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/forge/mocks"
	forge_types "github.com/wsoltysiak-byte/cheetah/v3/server/forge/types"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services/config"
	store_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/store/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/constant"
)

// cacheForge serves the given repository files and counts File and Dir calls.
func cacheForge(t *testing.T, files ...string) *forge_mocks.MockForge {
	t.Helper()
	f := forge_mocks.NewMockForge(t)
	dirs := map[string][]*forge_types.FileMeta{}
	for _, name := range files {
		f.On("File", mock.Anything, mock.Anything, mock.Anything, mock.Anything, name).Return([]byte("steps: []"), nil).Maybe()
		if dir := filepath.Dir(name); dir != "." {
			dirs[dir] = append(dirs[dir], &forge_types.FileMeta{Name: name, Data: []byte("steps: []")})
		}
	}
	for dir, metas := range dirs {
		f.On("Dir", mock.Anything, mock.Anything, mock.Anything, mock.Anything, dir).Return(metas, nil).Maybe()
	}
	f.On("File", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, &forge_types.ErrConfigNotFound{}).Maybe()
	f.On("Dir", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, &forge_types.ErrConfigNotFound{}).Maybe()
	return f
}

func fetchCache(t *testing.T, f *forge_mocks.MockForge, s *store_mocks.MockStore, repo *model.Repo, pipelineID int64) ([]*forge_types.FileMeta, error) {
	t.Helper()
	fetcher := config.NewForge(s, time.Second, 1, constant.DefaultConfigOrder, []string{".yaml", ".yml"})
	return fetcher.Fetch(t.Context(), f, &model.User{}, repo, &model.Pipeline{ID: pipelineID}, nil, false)
}

func TestFetchConfigPathCache(t *testing.T) {
	t.Run("cached file path needs one forge call", func(t *testing.T) {
		f := cacheForge(t, ".woodpecker.yml")
		repo := &model.Repo{ID: 7, LastConfigPath: ".woodpecker.yml"}

		files, err := fetchCache(t, f, store_mocks.NewMockStore(t), repo, 1)
		require.NoError(t, err)
		require.Len(t, files, 1)
		assert.Equal(t, ".woodpecker.yml", files[0].Name)
		f.AssertNumberOfCalls(t, "File", 1)
		f.AssertNumberOfCalls(t, "Dir", 0)
	})

	t.Run("cached folder path needs one Dir call", func(t *testing.T) {
		f := cacheForge(t, ".woodpecker/build.yaml")
		repo := &model.Repo{ID: 7, LastConfigPath: ".woodpecker/"}

		files, err := fetchCache(t, f, store_mocks.NewMockStore(t), repo, 1)
		require.NoError(t, err)
		require.Len(t, files, 1)
		assert.Equal(t, ".woodpecker/build.yaml", files[0].Name)
		f.AssertNumberOfCalls(t, "Dir", 1)
		f.AssertNumberOfCalls(t, "File", 0)
	})

	t.Run("cold cache scans in order and persists the winner", func(t *testing.T) {
		// .cheetah.yaml has priority over the legacy .woodpecker.yml
		f := cacheForge(t, ".woodpecker.yml", ".cheetah.yaml")
		s := store_mocks.NewMockStore(t)
		s.On("UpdateRepoLastConfigPath", mock.Anything, int64(7), ".cheetah.yaml").Return(nil).Once()

		files, err := fetchCache(t, f, s, &model.Repo{ID: 7}, 1)
		require.NoError(t, err)
		assert.Equal(t, ".cheetah.yaml", files[0].Name)
		// .cheetah/ (Dir), then .cheetah.yaml
		f.AssertNumberOfCalls(t, "Dir", 1)
		f.AssertNumberOfCalls(t, "File", 1)
	})

	t.Run("legacy path is found on cold cache", func(t *testing.T) {
		f := cacheForge(t, ".woodpecker.yml")
		s := store_mocks.NewMockStore(t)
		s.On("UpdateRepoLastConfigPath", mock.Anything, int64(7), ".woodpecker.yml").Return(nil).Once()

		files, err := fetchCache(t, f, s, &model.Repo{ID: 7}, 1)
		require.NoError(t, err)
		assert.Equal(t, ".woodpecker.yml", files[0].Name)
	})

	t.Run("renamed config misses cache, falls back and updates it", func(t *testing.T) {
		f := cacheForge(t, ".cheetah.yml")
		s := store_mocks.NewMockStore(t)
		s.On("UpdateRepoLastConfigPath", mock.Anything, int64(7), ".cheetah.yml").Return(nil).Once()

		files, err := fetchCache(t, f, s, &model.Repo{ID: 7, LastConfigPath: ".woodpecker.yml"}, 1)
		require.NoError(t, err)
		assert.Equal(t, ".cheetah.yml", files[0].Name)
		// cached .woodpecker.yml, then scan: .cheetah/ (Dir), .cheetah.yaml, .cheetah.yml
		f.AssertNumberOfCalls(t, "File", 3)
		f.AssertNumberOfCalls(t, "Dir", 1)
	})

	t.Run("cache miss prefers priority over the stale path", func(t *testing.T) {
		f := cacheForge(t, ".cheetah.yaml")
		s := store_mocks.NewMockStore(t)
		s.On("UpdateRepoLastConfigPath", mock.Anything, int64(7), ".cheetah.yaml").Return(nil).Once()

		files, err := fetchCache(t, f, s, &model.Repo{ID: 7, LastConfigPath: ".cheetah.yml"}, 1)
		require.NoError(t, err)
		assert.Equal(t, ".cheetah.yaml", files[0].Name)
	})

	t.Run("cached path outside the search list is ignored", func(t *testing.T) {
		f := cacheForge(t, ".cheetah.yaml")
		s := store_mocks.NewMockStore(t)
		s.On("UpdateRepoLastConfigPath", mock.Anything, int64(7), ".cheetah.yaml").Return(nil).Once()

		_, err := fetchCache(t, f, s, &model.Repo{ID: 7, LastConfigPath: "evil/secret.yml"}, 1)
		require.NoError(t, err)
		f.AssertNotCalled(t, "File", mock.Anything, mock.Anything, mock.Anything, mock.Anything, "evil/secret.yml")
	})

	t.Run("unchanged cached path is not written again", func(t *testing.T) {
		f := cacheForge(t, ".cheetah.yml")
		_, err := fetchCache(t, f, store_mocks.NewMockStore(t), &model.Repo{ID: 7, LastConfigPath: ".cheetah.yml"}, 1)
		require.NoError(t, err)
	})

	t.Run("user override ignores and does not persist cache", func(t *testing.T) {
		f := cacheForge(t, "ci/build.yml", ".cheetah.yml")
		repo := &model.Repo{ID: 7, Config: "ci/build.yml", LastConfigPath: ".cheetah.yml"}

		files, err := fetchCache(t, f, store_mocks.NewMockStore(t), repo, 1)
		require.NoError(t, err)
		assert.Equal(t, "ci/build.yml", files[0].Name)
		f.AssertNumberOfCalls(t, "File", 1)
		assert.Equal(t, ".cheetah.yml", repo.LastConfigPath)
	})

	t.Run("preview without persisted pipeline does not write", func(t *testing.T) {
		f := cacheForge(t, ".cheetah.yml")
		_, err := fetchCache(t, f, store_mocks.NewMockStore(t), &model.Repo{ID: 7}, 0)
		require.NoError(t, err)
	})

	t.Run("store failure does not fail the fetch", func(t *testing.T) {
		f := cacheForge(t, ".cheetah.yml")
		s := store_mocks.NewMockStore(t)
		s.On("UpdateRepoLastConfigPath", mock.Anything, int64(7), ".cheetah.yml").Return(errors.New("db down")).Once()

		_, err := fetchCache(t, f, s, &model.Repo{ID: 7}, 1)
		require.NoError(t, err)
	})

	t.Run("nothing found is still not found", func(t *testing.T) {
		f := cacheForge(t)
		_, err := fetchCache(t, f, store_mocks.NewMockStore(t), &model.Repo{ID: 7, LastConfigPath: ".cheetah.yml"}, 1)
		require.ErrorIs(t, err, &forge_types.ErrConfigNotFound{})
		// cached .cheetah.yml is probed once and skipped in the scan of the other entries
		f.AssertNumberOfCalls(t, "File", 4)
		f.AssertNumberOfCalls(t, "Dir", 2)
	})
}

func TestFetchConfigPathCacheDisabled(t *testing.T) {
	t.Setenv("CHEETAH_CONFIG_PATH_CACHE", "false")

	f := cacheForge(t, ".woodpecker.yml")
	// no store call expected: the mock fails the test on unexpected calls
	files, err := fetchCache(t, f, store_mocks.NewMockStore(t), &model.Repo{ID: 7, LastConfigPath: ".woodpecker.yml"}, 1)
	require.NoError(t, err)
	assert.Equal(t, ".woodpecker.yml", files[0].Name)
	// full ordered scan up to and including .woodpecker.yml
	f.AssertNumberOfCalls(t, "Dir", 2)
	f.AssertNumberOfCalls(t, "File", 4)
}

func TestFetchConfigPathCacheLegacyEnv(t *testing.T) {
	t.Setenv("WOODPECKER_CONFIG_PATH_CACHE", "false")

	f := cacheForge(t, ".cheetah.yml")
	_, err := fetchCache(t, f, store_mocks.NewMockStore(t), &model.Repo{ID: 7}, 1)
	require.NoError(t, err)
}
