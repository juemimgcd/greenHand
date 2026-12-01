package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"
)

var errOpen = errors.New("upstream circuit open")

type breaker struct {
	base       http.RoundTripper
	mu         sync.Mutex
	failures   int
	retryAt    time.Time
	probing    bool
	generation uint64
}

func (b *breaker) RoundTrip(r *http.Request) (*http.Response, error) {
	b.mu.Lock()
	if b.probing || time.Now().Before(b.retryAt) {
		b.mu.Unlock()
		if r.Body != nil {
			if err := r.Body.Close(); err != nil {
				log.Printf("关闭被熔断请求的正文: %v", err)
			}
		}
		return nil, errOpen
	}
	probe := !b.retryAt.IsZero()
	if probe {
		b.probing = true
	}
	generation := b.generation
	b.mu.Unlock()

	resp, err := b.base.RoundTrip(r)

	b.mu.Lock()
	defer b.mu.Unlock()
	if generation != b.generation {
		log.Printf("忽略 %s 的旧结果：请求属于第 %d 轮，当前第 %d 轮", r.URL.Host, generation, b.generation)
		return resp, err
	}
	b.probing = false
	if errors.Is(r.Context().Err(), context.Canceled) {
		return resp, err
	}
	if err == nil && resp.StatusCode < 500 {
		b.failures = 0
		b.retryAt = time.Time{}
		return resp, nil
	}
	b.failures++
	if probe || b.failures >= 2 {
		b.retryAt = time.Now().Add(5 * time.Second)
		b.generation++
	}
	return resp, err
}
