package transport

import (
	"context"
	"errors"
	"io"
)

func readBody(r io.Reader, maxBody int64) ([]byte, error) {
	if maxBody <= 0 {
		maxBody = 8 << 20
	}
	if maxBody == 1<<63-1 {
		maxBody--
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBody+1))
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	if int64(len(data)) > maxBody {
		return nil, ErrBodyTooLarge
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}
