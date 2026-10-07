package apply

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/tags"
)

// TrackObs is a master file as observed.
type TrackObs struct {
	// Path is where the file was found, root-relative.
	Path    string
	Missing bool
	Size    int64
	Mtime   int64
	Tags    map[string][]string
	// Art is the SHA-256 of the managed front cover, or "".
	Art        string
	FrontIndex int
	// Fresh is set when the tags were read now rather than taken from the
	// cached observation.
	Fresh bool
	// Audio is the file's audio identity as observed: its STREAMINFO MD5,
	// or its decoded-audio MD5 when that is zero. Empty when unknown.
	Audio string
	// AudioMismatch is set when Audio differs from the catalog's audio
	// identity: the file was replaced outside Turnip.
	AudioMismatch bool
}

// Same reports whether two observations saw the same file: stat, tags,
// art, and, when both know it, audio identity.
func (o TrackObs) Same(other TrackObs) bool {
	if o.Missing != other.Missing || o.Size != other.Size || o.Mtime != other.Mtime || o.Art != other.Art {
		return false
	}
	if o.Audio != "" && other.Audio != "" && o.Audio != other.Audio {
		return false
	}
	return catalog.SameTags(o.Tags, other.Tags)
}

// ObserveTrack stats a track at rel and reads its tags when the stat
// differs from the cached observation or fresh is set.
func ObserveTrack(root fsafe.Root, t *catalog.Track, rel string, fresh bool) (TrackObs, error) {
	obs := TrackObs{Path: rel, FrontIndex: -1}
	abs, err := root.Abs(rel)
	if err != nil {
		return obs, err
	}
	info, err := os.Lstat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		obs.Missing = true
		return obs, nil
	}
	if err != nil {
		return obs, err
	}
	if !info.Mode().IsRegular() {
		return obs, &fsafe.PathError{Path: rel, Reason: "not a regular file"}
	}
	obs.Size, obs.Mtime = info.Size(), info.ModTime().UnixNano()

	cached := rel == t.Row.Path && t.Row.Missing == 0 &&
		obs.Size == t.Row.ObservedSize && obs.Mtime == t.Row.ObservedMtime
	if cached && !fresh {
		obs.Tags, err = catalog.DecodeTags(t.Row.ObservedTags)
		if err != nil {
			return obs, err
		}
		obs.Art = t.Row.ObservedArt
		obs.Audio = t.Row.ObservedAudio
		obs.AudioMismatch = obs.Audio != "" && obs.Audio != t.Row.AudioMd5
		// The front index is only needed for writes, which always reread.
		return obs, nil
	}
	return readTrack(abs, t, obs)
}

// ReadTrack always rereads a track's tags, as a writer must before
// changing it.
func ReadTrack(root fsafe.Root, t *catalog.Track, rel string) (TrackObs, error) {
	return ObserveTrack(root, t, rel, true)
}

func readTrack(abs string, t *catalog.Track, obs TrackObs) (TrackObs, error) {
	f, err := tags.Read(abs)
	if err != nil {
		return obs, err
	}
	obs.Tags = f.Tags
	obs.FrontIndex = f.FrontIndex
	if f.Front != nil {
		obs.Art = fsafe.HashBytes(f.Front)
	}
	obs.Fresh = true
	// Decoding is only needed for files without a STREAMINFO MD5, and
	// only when their stat changed.
	obs.Audio, err = flac.AudioIdentity(context.Background(), abs)
	if err != nil {
		return obs, err
	}
	obs.AudioMismatch = obs.Audio != t.Row.AudioMd5
	return obs, nil
}

// AssetObs is an album asset as observed.
type AssetObs struct {
	Path    string
	Missing bool
	Size    int64
	Mtime   int64
	Hash    string
	// Data is the content, read for covers only.
	Data []byte
}

// ObserveAsset stats an asset and hashes it when the stat changed or its
// content is needed.
func ObserveAsset(root fsafe.Root, a dbq.Asset, rel string, needData bool) (AssetObs, error) {
	obs := AssetObs{Path: rel}
	abs, err := root.Abs(rel)
	if err != nil {
		return obs, err
	}
	info, err := os.Lstat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		obs.Missing = true
		return obs, nil
	}
	if err != nil {
		return obs, err
	}
	if !info.Mode().IsRegular() {
		return obs, &fsafe.PathError{Path: rel, Reason: "not a regular file"}
	}
	obs.Size, obs.Mtime = info.Size(), info.ModTime().UnixNano()
	if needData {
		obs.Data, err = os.ReadFile(abs)
		if err != nil {
			return obs, err
		}
		obs.Hash = fsafe.HashBytes(obs.Data)
		return obs, nil
	}
	if rel == a.Path && obs.Size == a.ObservedSize && obs.Mtime == a.ObservedMtime {
		obs.Hash = a.Hash
		return obs, nil
	}
	obs.Hash, _, err = fsafe.Hash(abs)
	return obs, err
}

// FindMoved looks for a track at its desired path after a crash between
// moving it and recording the move: a file there with the same audio
// identity is the track.
func FindMoved(ctx context.Context, root fsafe.Root, t *catalog.Track, desired string) (bool, error) {
	if desired == "" || desired == t.Row.Path {
		return false, nil
	}
	abs, err := root.Abs(desired)
	if err != nil {
		return false, nil
	}
	if ok, err := fsafe.Exists(abs); err != nil || !ok {
		return false, err
	}
	id, err := flac.AudioIdentity(ctx, abs)
	if err != nil {
		return false, nil
	}
	return id == t.Row.AudioMd5, nil
}
