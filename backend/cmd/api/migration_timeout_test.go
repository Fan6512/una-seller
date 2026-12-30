package main

import (
	"testing"
	"time"
)

func TestOfflineMigrationTimeout(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want time.Duration
	}{
		{nil, 15 * time.Second}, {[]string{"--timeout", "90s"}, 90 * time.Second}, {[]string{"--timeout", "1h"}, time.Hour}, {[]string{"--timeout", "0"}, 0}, {[]string{"--timeout", "1ms"}, 0}, {[]string{"--timeout", "2h"}, 0}, {[]string{"--unknown", "1m"}, 0}, {[]string{"1m"}, 0}, {[]string{"--timeout", "1m", "extra"}, 0},
	} {
		got, err := offlineMigrationTimeout(tc.args)
		if got != tc.want || (err != nil) != (tc.want == 0) {
			t.Errorf("%v: got %v err %v", tc.args, got, err)
		}
	}
}
