package meta

import (
	"regexp"
	"strings"
)

// featArtistRe finds the first token that separates a main artist from
// the rest of an artist string, as beets' ftintitle split_on_feat did
// (feat_tokens for artists).
var featArtistRe = regexp.MustCompile(`(?i)\s(?:ft|featuring|feat|feat\.|ft\.|with|vs|and|con|&)\s`)

// featTitleRe finds a featuring token already in a title (beets'
// contains_feat).
var featTitleRe = regexp.MustCompile(`(?i)[\s(\[](?:ft|featuring|feat|feat\.|ft\.)\s`)

// MoveFeatured is beets' ftintitle: when a track's artist holds the album
// artist plus a featured part, the artist becomes the album artist and
// the featured part is appended to the title in format ("{}" is replaced),
// unless the title already names one. Otherwise artist and title are
// returned unchanged.
func MoveFeatured(artist, albumArtist, title, format string) (string, string) {
	artist, albumArtist = strings.TrimSpace(artist), strings.TrimSpace(albumArtist)
	if _, featured := splitOnFeat(artist); featured == "" || albumArtist == "" || albumArtist == artist {
		return artist, title
	}
	feat := findFeatPart(artist, albumArtist)
	if feat == "" {
		return artist, title
	}
	if !featTitleRe.MatchString(title) {
		title = title + " " + strings.Replace(format, "{}", feat, 1)
	}
	return albumArtist, title
}

// splitOnFeat splits s at its first featuring token.
func splitOnFeat(s string) (string, string) {
	loc := featArtistRe.FindStringIndex(s)
	if loc == nil {
		return strings.TrimSpace(s), ""
	}
	return strings.TrimSpace(s[:loc[0]]), strings.TrimSpace(s[loc[1]:])
}

// findFeatPart returns the featured part of artist relative to the album
// artist: what follows it after a featuring token, or, when the album
// artist ends the string, what precedes it.
func findFeatPart(artist, albumArtist string) string {
	before, after, found := strings.Cut(artist, albumArtist)
	if !found {
		return ""
	}
	if after != "" {
		// Leading space so a token right after the album artist matches.
		_, feat := splitOnFeat(" " + after)
		return feat
	}
	lhs, _ := splitOnFeat(before + " ")
	return lhs
}
