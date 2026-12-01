package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"
)

type chatInput struct {
	Prompt string `json:"prompt"`
}

func chat(w http.ResponseWriter, r *http.Request) {
	log.Printf("收到 %s %s，来自 %s", r.Method, r.URL.Path, r.RemoteAddr)
	log.Printf("上游收到 Authorization: %t", r.Header.Get("Authorization") != "")

	if r.URL.Query().Get("fail") == "1" {
		http.Error(w, "simulated failure", 503)
		return
	}

	var input chatInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		log.Printf("读取 prompt: %v", err)
		http.Error(w, "expected JSON body", http.StatusBadRequest)
		return
	}
	if r.URL.Query().Get("slow") == "1" {
		select {
		case <-time.After(5 * time.Second):
			log.Print("等待结束，准备写响应")
		case <-r.Context().Done():
			log.Printf("上游提前结束: %v", r.Context().Err())
			return
		}
	}

	if r.URL.Query().Get("stream") == "1" {
		w.Header().Set("Content-Type", "text/event-stream")
		flush := http.NewResponseController(w)
		for _, word := range []string{"正在", "生成", "回答"} {
			select {
			case <-r.Context().Done():
				log.Printf("生成中止: %v", r.Context().Err())
				return
			case <-time.After(time.Second):
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", word); err != nil {
				log.Printf("写事件: %v", err)
				return
			}
			if err := flush.Flush(); err != nil {
				log.Printf("刷新事件: %v", err)
				return
			}
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]string{"reply": input.Prompt}); err != nil {
		log.Printf("写响应: %v", err)
	}
}

func main() {
	http.HandleFunc("POST /v1/chat/completions", chat)
	address := os.Getenv("UPSTREAM_ADDR")
	if address == "" {
		address = "127.0.0.1:9001"
	}
	log.Fatal(http.ListenAndServe(address, nil))
}
