package piagent

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsProcessExit(t *testing.T) {
	cases := map[string]struct {
		err  error
		want bool
	}{
		"process dead":      {ErrProcessDead, true},
		"wrapped dead":      {fmt.Errorf("turn: %w", ErrProcessDead), true},
		"killed":            {&ExitError{Err: errors.New("signal: killed")}, true},
		"sigterm":           {&ExitError{Err: errors.New("signal: terminated")}, true},
		"exit status":       {&ExitError{Err: errors.New("exit status 2")}, true},
		"ordinary failure":  {errors.New("provider overloaded"), false},
		"context canceled":  {context.Canceled, false},
		"session not found": {ErrSessionNotFound, false},
		"nil":               {nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsProcessExit(tc.err))
		})
	}
}
