package kyc

import (
	"io"
	"strings"
	"sync/atomic"
)

func atomic32(p *int32) int32 { return atomic.LoadInt32(p) }

func httpBody(s string) io.ReadCloser { return io.NopCloser(strings.NewReader(s)) }
