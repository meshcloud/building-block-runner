package cache

import (
	"bufio"
	"context"
	"errors"
	"io"
	"time"
)

// source opens the response of one upstream for an object.
type source func(ctx context.Context) (body io.ReadCloser, size int64, err error)

type racedBody struct {
	io.Reader

	close func() error
}

func (b racedBody) Close() error { return b.close() }

type raceResult struct {
	index int
	body  io.ReadCloser
	size  int64
	err   error
}

// race opens the first source, and the next one when the sources started so far gave no first byte within hedge or
// one of them failed. The first source to deliver a byte wins, and race cancels the others.
func race(ctx context.Context, hedge time.Duration, sources ...source) (io.ReadCloser, int64, error) {
	results := make(chan raceResult, len(sources))
	cancels := make([]context.CancelFunc, 0, len(sources))
	launch := func() {
		index := len(cancels)
		sourceCtx, cancel := context.WithCancel(ctx)
		cancels = append(cancels, cancel)
		go func() { results <- firstByte(sourceCtx, index, sources[index]) }()
	}
	launch()
	pending := 1
	hedgeTimer := time.NewTimer(hedge)
	defer hedgeTimer.Stop()
	var errs []error
	for pending > 0 {
		select {
		case <-hedgeTimer.C:
			if len(cancels) < len(sources) {
				launch()
				pending++
			}
		case result := <-results:
			pending--
			if result.err == nil {
				for index, cancel := range cancels {
					if index != result.index {
						cancel()
					}
				}
				go discardLosers(results, pending)
				winnerCancel := cancels[result.index]
				return racedBody{Reader: result.body, close: func() error {
					defer winnerCancel()
					return result.body.Close()
				}}, result.size, nil
			}
			cancels[result.index]()
			errs = append(errs, result.err)
			if len(cancels) < len(sources) {
				launch()
				pending++
				hedgeTimer.Reset(hedge)
			}
		}
	}
	return nil, 0, errors.Join(errs...)
}

func firstByte(ctx context.Context, index int, open source) raceResult {
	upstream, size, err := open(ctx)
	if err != nil {
		return raceResult{index: index, err: err}
	}
	body := bufio.NewReader(upstream)
	if _, err := body.Peek(1); err != nil && !errors.Is(err, io.EOF) {
		_ = upstream.Close()
		return raceResult{index: index, err: err}
	}
	return raceResult{index: index, body: racedBody{Reader: body, close: upstream.Close}, size: size}
}

func discardLosers(results <-chan raceResult, pending int) {
	for range pending {
		if result := <-results; result.body != nil {
			_ = result.body.Close()
		}
	}
}
