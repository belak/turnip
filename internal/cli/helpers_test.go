package cli

// mbService is the MusicBrainz service every test run talks to. Nothing
// listens there, so no test reaches the real service.
var mbService = &MusicBrainz{URL: "http://127.0.0.1:1"}
