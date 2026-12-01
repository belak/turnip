package testkit

import (
	"crypto/md5"
	"encoding/hex"
	"time"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/tags"
)

// File builds an album file from alternating tag names and values, with an
// audio identity made from its name and a length of 400 ms.
func File(name string, kv ...string) inspect.File {
	sum := md5.Sum([]byte(name))
	return FileWithID(name, hex.EncodeToString(sum[:]), kv...)
}

// FileWithID is File with the audio identity given.
func FileWithID(name, id string, kv ...string) inspect.File {
	t := map[string][]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		t[kv[i]] = append(t[kv[i]], kv[i+1])
	}
	return inspect.File{
		Name: name, AudioID: id, Tags: t, Values: meta.FromTags(t),
		Audio: tags.Audio{Format: "FLAC", Length: 400 * time.Millisecond},
	}
}

// Album is an album directory holding files.
func Album(dir string, files ...inspect.File) *inspect.Album {
	return &inspect.Album{Dir: dir, Files: files}
}

// ApplyEdits returns the album as it is after edits are written: each
// file's text and ReplayGain tags changed as the writer changes them.
func ApplyEdits(a *inspect.Album, edits []retag.Edit) *inspect.Album {
	out := &inspect.Album{Dir: a.Dir, Other: a.Other}
	for _, f := range a.Files {
		for _, e := range edits {
			if e.Name == f.Name {
				f.Tags = e.Change.Apply(f.Tags)
				f.Values = meta.FromTags(f.Tags)
			}
		}
		out.Files = append(out.Files, f)
	}
	return out
}
