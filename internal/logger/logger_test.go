package logger

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestConcurrentFirstCallsShareOneLogger(t *testing.T) {
	loggers := make(chan *zap.Logger, 2)
	for range 2 {
		go func() { loggers <- Get() }()
	}
	first := <-loggers
	second := <-loggers
	require.NotNil(t, first)
	require.Same(t, first, second)
}
