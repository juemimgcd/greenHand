package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"time"
)

const target = "http://127.0.0.1:9001"
const path = "/v1/chat/completions"

var client = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func relay(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, target+r.URL.RequestURI(), r.Body)
	if err != nil {
		log.Printf("构造上游请求: %v", err)
		http.Error(w, "invalid upstream request", http.StatusInternalServerError)
		return
	}
	req.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("上游请求结束: %v", err)
		if r.Context().Err() != nil {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			http.Error(w, "upstream timed out", http.StatusGatewayTimeout)
			return
		}
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil {
		log.Printf("复制上游响应: %v", err)
		panic(http.ErrAbortHandler)
	}
}

func main() {
	http.HandleFunc("POST "+path, relay)
	log.Fatal(http.ListenAndServe("127.0.0.1:8080", nil))
}
