package logger

import "testing"

func TestSplitDockerTimestamp(t *testing.T) {
	ts, rest, ok := splitDockerTimestamp("2026-12-09T17:14:03.123456789Z [12:00:00 INFO]: Done")
	if !ok || rest != "[12:00:00 INFO]: Done" || ts.Year() != 2026 {
		t.Fatalf("got (%v, %q, %v)", ts, rest, ok)
	}
	if _, rest, ok := splitDockerTimestamp("[12:00:00 INFO]: no timestamp"); ok || rest != "[12:00:00 INFO]: no timestamp" {
		t.Fatalf("line without timestamp should be returned unchanged")
	}
}
