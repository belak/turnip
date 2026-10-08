package cli

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/apply"
)

func TestPrintTagChangesGroups(t *testing.T) {
	var tracks []trackChanges
	for i := 1; i <= 6; i++ {
		name := fmt.Sprintf("%02d.flac", i)
		changes := []apply.FieldDiff{
			{Tag: "YEAR", Observed: []string{"1999"}},
			{Tag: "TRACK", Observed: []string{fmt.Sprint(i)}},
			{Tag: "REPLAYGAIN_TRACK_GAIN", Observed: []string{"1 dB"}, Desired: []string{"2 dB"}},
		}
		switch i {
		case 1:
			changes = append(changes, apply.FieldDiff{Tag: "ORIGINALDATE", Observed: []string{"1999"}, Desired: []string{"1999-05-18"}})
		case 2, 3:
			changes = append(changes, apply.FieldDiff{Tag: "COMPOSER", Desired: []string{"A"}})
		}
		tracks = append(tracks, trackChanges{Name: name, Changes: changes})
	}

	var buf bytes.Buffer
	printTagChanges(&buf, "tags", tracks, 6, true)
	assert.Equal(t, `  tags      +COMPOSER "A"  (02.flac, 03.flac)
  tags      ~ORIGINALDATE "1999" -> "1999-05-18"  (01.flac)
  tags      TRACK: 6 different values on all 6 track(s)
  tags      -YEAR "1999"  (all 6 track(s))
`, buf.String())
}
