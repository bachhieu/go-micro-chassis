package contract

import (
	"context"
	"log/slog"
	"time"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// DefaultSlowThreshold is how long a request may take before the transports
// log it as slow.
const DefaultSlowThreshold = time.Second

// AccessLog says which requests a server logs.
type AccessLog struct {
	// Enabled logs every request.
	Enabled bool
	// SlowThreshold logs a request that took this long or longer, also when
	// Enabled is false; 0 turns it off.
	SlowThreshold time.Duration
}

// Log writes the record of a request: at error when it failed on the server
// side, at warn when it was slow, else at info. A slow one has slow=true.
func (a AccessLog) Log(ctx context.Context, msg string, failed bool, duration time.Duration, attrs ...any) {
	slow := a.SlowThreshold > 0 && duration >= a.SlowThreshold
	if !a.Enabled && !slow {
		return
	}
	attrs = append(attrs, slog.Duration("duration", duration), slog.String("request_id", RequestIDFrom(ctx)))
	if slow {
		attrs = append(attrs, slog.Bool("slow", true))
	}
	switch {
	case failed:
		logger.Error(ctx, msg, attrs...)
	case slow:
		logger.Warn(ctx, msg, attrs...)
	default:
		logger.Info(ctx, msg, attrs...)
	}
}
