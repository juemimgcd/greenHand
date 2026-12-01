package main

import (
	"net/http"
	"sync"
	"time"
)

func limit(maxRequests int, next http.Handler) http.Handler {
	var mu sync.Mutex
	var until time.Time
	used := 0
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		now := time.Now()
		if !now.Before(until) {
			until = now.Add(10 * time.Second)
			used = 0
		}
		allowed := used < maxRequests
		if allowed {
			used++
		}
		mu.Unlock()

		if !allowed {
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}
