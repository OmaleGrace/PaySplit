package kyc

import (
	"bytes"
	"context"
	"io"
	"time"
)

// webhookBudget keeps webhook handling inside Bytid's 10 second reply window.
const webhookBudget = 8 * time.Second

// timeNow is a variable so tests can pin the clock.
var timeNow = time.Now

func contextWithTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, d)
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }
