package main

import (
	"log"
	"net/http"
	"os"
)

const path = "/v1/chat/completions"

func main() {
	key := os.Getenv("GATEWAY_KEY")
	if key == "" {
		log.Fatal("请设置 GATEWAY_KEY")
	}
	proxy := proxyFor("127.0.0.1:9001")
	http.Handle("POST "+path, authenticate(key, proxy))
	log.Fatal(http.ListenAndServe("127.0.0.1:8080", nil))
}
