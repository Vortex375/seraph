// Copyright © 2026 Benjamin Schmitz

// This file is part of Seraph <https://github.com/Vortex375/seraph>.

// Seraph is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License
// as published by the Free Software Foundation,
// either version 3 of the License, or (at your option)
// any later version.

// Seraph is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.

// You should have received a copy of the GNU Affero General Public License
// along with Seraph.  If not, see <http://www.gnu.org/licenses/>.

package fileprovider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/webdav"
)

func TestLocalDirRenameNoReplace(t *testing.T) {
	t.Run("publishes a complete staged file", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "staging"), []byte("complete"), 0666))
		fsys := NewLocalDir(dir)

		err := fsys.RenameNoReplace(context.Background(), "staging", "target")

		require.NoError(t, err)
		content, err := os.ReadFile(filepath.Join(dir, "target"))
		require.NoError(t, err)
		assert.Equal(t, "complete", string(content))
		assert.NoFileExists(t, filepath.Join(dir, "staging"))
	})

	t.Run("preserves an existing destination", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "staging"), []byte("new"), 0666))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "target"), []byte("old"), 0666))
		fsys := NewLocalDir(dir)

		err := fsys.RenameNoReplace(context.Background(), "staging", "target")

		assert.ErrorIs(t, err, fs.ErrExist)
		content, readErr := os.ReadFile(filepath.Join(dir, "target"))
		require.NoError(t, readErr)
		assert.Equal(t, "old", string(content))
		assert.FileExists(t, filepath.Join(dir, "staging"), "the caller still owns and discards the staging file")
	})

	t.Run("concurrent creators have exactly one winner", func(t *testing.T) {
		dir := t.TempDir()
		fsys := NewLocalDir(dir)
		const creators = 16
		start := make(chan struct{})
		errs := make(chan error, creators)
		var wg sync.WaitGroup

		for i := 0; i < creators; i++ {
			staging := fmt.Sprintf("staging-%d", i)
			require.NoError(t, os.WriteFile(filepath.Join(dir, staging), []byte(staging), 0666))
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs <- fsys.RenameNoReplace(context.Background(), staging, "target")
			}()
		}
		close(start)
		wg.Wait()
		close(errs)

		winners := 0
		for err := range errs {
			if err == nil {
				winners++
			} else {
				assert.True(t, errors.Is(err, fs.ErrExist), "unexpected create-only error: %v", err)
			}
		}
		assert.Equal(t, 1, winners)
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Len(t, entries, creators, "one target plus every losing staging file")
	})
}

func TestRenameNoReplaceDoesNotFallBackToReplace(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "staging"), []byte("new"), 0666))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "target"), []byte("old"), 0666))

	err := RenameNoReplace(context.Background(), webdav.Dir(dir), "staging", "target")

	assert.ErrorIs(t, err, ErrNoReplaceUnsupported)
	content, readErr := os.ReadFile(filepath.Join(dir, "target"))
	require.NoError(t, readErr)
	assert.Equal(t, "old", string(content))
}
