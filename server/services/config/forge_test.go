// Copyright 2022 Woodpecker Authors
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
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/wsoltysiak-byte/cheetah/v3/server/forge/mocks"
	forge_types "github.com/wsoltysiak-byte/cheetah/v3/server/forge/types"
	"github.com/wsoltysiak-byte/cheetah/v3/server/model"
	"github.com/wsoltysiak-byte/cheetah/v3/server/services/config"
	store_mocks "github.com/wsoltysiak-byte/cheetah/v3/server/store/mocks"
	"github.com/wsoltysiak-byte/cheetah/v3/shared/constant"
)

func TestFetch(t *testing.T) {
	t.Parallel()

	type file struct {
		name string
		data []byte
	}

	dummyData := []byte("TEST")

	testTable := []struct {
		name              string
		repoConfig        string
		files             []file
		expectedFileNames []string
		wantErr           bool
	}{
		{
			name:       "Default config - .cheetah/",
			repoConfig: "",
			files: []file{{
				name: ".cheetah/text.txt",
				data: dummyData,
			}, {
				name: ".cheetah/release.yml",
				data: dummyData,
			}, {
				name: ".cheetah/image.png",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".cheetah/release.yml",
			},
			wantErr: false,
		},
		{
			name:       "Default config with .yaml - .cheetah/",
			repoConfig: "",
			files: []file{{
				name: ".cheetah/text.txt",
				data: dummyData,
			}, {
				name: ".cheetah/release.yaml",
				data: dummyData,
			}, {
				name: ".cheetah/image.png",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".cheetah/release.yaml",
			},
			wantErr: false,
		},
		{
			name:       "Default config with .yaml, .yml mix - .cheetah/",
			repoConfig: "",
			files: []file{{
				name: ".cheetah/text.txt",
				data: dummyData,
			}, {
				name: ".cheetah/release.yaml",
				data: dummyData,
			}, {
				name: ".cheetah/other.yml",
				data: dummyData,
			}, {
				name: ".cheetah/image.png",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".cheetah/release.yaml",
				".cheetah/other.yml",
			},
			wantErr: false,
		},
		{
			name:       "Default config check .cheetah.yaml before .cheetah.yml",
			repoConfig: "",
			files: []file{{
				name: ".cheetah.yaml",
				data: dummyData,
			}, {
				name: ".cheetah.yml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".cheetah.yaml",
			},
			wantErr: false,
		},
		{
			name:       "Override via API with custom config",
			repoConfig: "",
			files: []file{{
				name: ".cheetah.yml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".cheetah.yml",
			},
			wantErr: false,
		},
		{
			name:       "Use old config on 204 response",
			repoConfig: "",
			files: []file{{
				name: ".cheetah.yaml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".cheetah.yaml",
			},
			wantErr: false,
		},
		{
			name:              "Default config - Empty repo",
			repoConfig:        "",
			files:             []file{},
			expectedFileNames: []string{},
			wantErr:           true,
		},
		{
			name:       "Default config - Additional sub-folders",
			repoConfig: "",
			files: []file{{
				name: ".cheetah/test.yml",
				data: dummyData,
			}, {
				name: ".cheetah/sub-folder/config.yml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".cheetah/test.yml",
			},
			wantErr: false,
		},
		{
			name:       "Default config - Additional none .yml files",
			repoConfig: "",
			files: []file{{
				name: ".cheetah/notes.txt",
				data: dummyData,
			}, {
				name: ".cheetah/image.png",
				data: dummyData,
			}, {
				name: ".cheetah/test.yml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".cheetah/test.yml",
			},
			wantErr: false,
		},
		{
			name:       "Default config - Empty Folder",
			repoConfig: " ",
			files: []file{{
				name: ".cheetah/.keep",
				data: dummyData,
			}, {
				name: ".cheetah.yml",
				data: nil,
			}, {
				name: ".cheetah.yaml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".cheetah.yaml",
			},
			wantErr: false,
		},
		{
			name:       "Special config - folder (ignoring default files)",
			repoConfig: ".my-ci-folder/",
			files: []file{{
				name: ".cheetah/test.yml",
				data: dummyData,
			}, {
				name: ".cheetah.yml",
				data: dummyData,
			}, {
				name: ".cheetah.yaml",
				data: dummyData,
			}, {
				name: ".my-ci-folder/test.yml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".my-ci-folder/test.yml",
			},
			wantErr: false,
		},
		{
			name:       "Special config - folder",
			repoConfig: ".my-ci-folder/",
			files: []file{{
				name: ".my-ci-folder/test.yml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".my-ci-folder/test.yml",
			},
			wantErr: false,
		},
		{
			name:       "Special config - subfolder",
			repoConfig: ".my-ci-folder/my-config/",
			files: []file{{
				name: ".my-ci-folder/my-config/test.yml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".my-ci-folder/my-config/test.yml",
			},
			wantErr: false,
		},
		{
			name:       "Special config - file",
			repoConfig: ".config.yml",
			files: []file{{
				name: ".config.yml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".config.yml",
			},
			wantErr: false,
		},
		{
			name:       "Special config - file inside subfolder",
			repoConfig: ".my-ci-folder/sub-folder/config.yml",
			files: []file{{
				name: ".my-ci-folder/sub-folder/config.yml",
				data: dummyData,
			}},
			expectedFileNames: []string{
				".my-ci-folder/sub-folder/config.yml",
			},
			wantErr: false,
		},
		{
			name:              "Special config - empty repo",
			repoConfig:        ".config.yml",
			files:             []file{},
			expectedFileNames: []string{},
			wantErr:           true,
		},
	}

	for _, tt := range testTable {
		t.Run(tt.name, func(t *testing.T) {
			repo := &model.Repo{Owner: "laszlocph", Name: "multipipeline", Config: tt.repoConfig}

			f := new(mocks.MockForge)
			dirs := make(map[string][]*forge_types.FileMeta)
			for _, file := range tt.files {
				f.On("File", mock.Anything, mock.Anything, mock.Anything, mock.Anything, file.name).Once().Return(file.data, nil)
				path := filepath.Dir(file.name)
				if path != "." {
					dirs[path] = append(dirs[path], &forge_types.FileMeta{
						Name: file.name,
						Data: file.data,
					})
				}
			}

			for path, files := range dirs {
				f.On("Dir", mock.Anything, mock.Anything, mock.Anything, mock.Anything, path).Once().Return(files, nil)
			}

			// if the previous mocks do not match return not found errors
			f.On("File", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, fmt.Errorf("file not found"))
			f.On("Dir", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil, fmt.Errorf("directory not found"))

			configFetcher := config.NewForge(
				nil,
				time.Second*3,
				3,
				constant.DefaultConfigOrder,
				[]string{".yaml", ".yml"},
			)
			files, err := configFetcher.Fetch(
				t.Context(),
				f,
				&model.User{AccessToken: "xxx"},
				repo,
				&model.Pipeline{Commit: "89ab7b2d6bfb347144ac7c557e638ab402848fee"},
				nil,
				false,
			)
			if tt.wantErr {
				require.Error(t, err, "expected an error")
			} else {
				require.NoError(t, err, "error fetching config")
			}

			matchingFiles := make([]string, len(files))
			for i := range files {
				matchingFiles[i] = files[i].Name
			}
			assert.ElementsMatch(t, tt.expectedFileNames, matchingFiles, "expected some other pipeline files")
		})
	}
}

func TestFetchTimeout(t *testing.T) {
	t.Parallel()

	blockUntilDone := func(args mock.Arguments) {
		ctx, ok := args.Get(0).(context.Context)
		if !ok {
			t.Fatal("first forge argument is not a context")
		}
		<-ctx.Done()
	}
	// what an HTTP client returns when the request context hits its deadline
	httpDeadlineErr := fmt.Errorf("Get \"https://forge.example/api\": %w", context.DeadlineExceeded)

	testTable := []struct {
		name       string
		repoConfig string
		wantErr    string
	}{
		{
			name:       "default config order",
			repoConfig: "",
			wantErr:    "forge did not answer within 20ms (tried 2 times) while fetching '.cheetah/', '.cheetah.yaml', '.cheetah.yml', '.woodpecker/', '.woodpecker.yaml', '.woodpecker.yml'; the forge may be overloaded, try again later. Admins can raise CHEETAH_FORGE_TIMEOUT",
		},
		{
			name:       "user defined config",
			repoConfig: "ci/build.yaml",
			wantErr:    "forge did not answer within 20ms (tried 2 times) while fetching 'ci/build.yaml'; the forge may be overloaded, try again later. Admins can raise CHEETAH_FORGE_TIMEOUT",
		},
	}

	for _, tt := range testTable {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := new(mocks.MockForge)
			f.On("File", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Run(blockUntilDone).Return(nil, httpDeadlineErr)
			f.On("Dir", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Run(blockUntilDone).Return(nil, httpDeadlineErr)

			configFetcher := config.NewForge(nil, 20*time.Millisecond, 2, constant.DefaultConfigOrder, []string{".yaml", ".yml"})
			files, err := configFetcher.Fetch(
				t.Context(),
				f,
				&model.User{AccessToken: "xxx"},
				&model.Repo{Owner: "owner", Name: "repo", Config: tt.repoConfig},
				&model.Pipeline{Commit: "89ab7b2d6bfb347144ac7c557e638ab402848fee"},
				nil,
				false,
			)
			assert.Nil(t, files)
			require.EqualError(t, err, tt.wantErr)
			assert.ErrorIs(t, err, &forge_types.ErrConfigFetchTimeout{})
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			assert.NotErrorIs(t, err, &forge_types.ErrConfigNotFound{})
		})
	}

	t.Run("parent deadline is not reported as forge timeout", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		f := new(mocks.MockForge)
		f.On("File", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Run(blockUntilDone).Return(nil, httpDeadlineErr)
		f.On("Dir", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Run(blockUntilDone).Return(nil, httpDeadlineErr)

		configFetcher := config.NewForge(nil, time.Minute, 1, constant.DefaultConfigOrder, []string{".yaml", ".yml"})
		_, err := configFetcher.Fetch(
			ctx,
			f,
			&model.User{AccessToken: "xxx"},
			&model.Repo{Owner: "owner", Name: "repo"},
			&model.Pipeline{Commit: "89ab7b2d6bfb347144ac7c557e638ab402848fee"},
			nil,
			false,
		)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.NotErrorIs(t, err, &forge_types.ErrConfigFetchTimeout{})
	})
}

// cacheForge serves the given repository files and counts File and Dir calls.
func cacheForge(t *testing.T, files ...string) *mocks.MockForge {
	t.Helper()
	f := mocks.NewMockForge(t)
	dirs := make(map[string][]*forge_types.FileMeta)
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

func fetchCache(t *testing.T, f *mocks.MockForge, s *store_mocks.MockStore, repo *model.Repo, pipelineID int64) ([]*forge_types.FileMeta, error) {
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
