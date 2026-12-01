package main

import (
	"flag"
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
	maxRequests := flag.Int("max-requests", 2, "每十秒最多放行的请求数")
	flag.Parse()
	if *maxRequests < 1 {
		log.Fatal("-max-requests 必须大于零")
	}
	a := proxyFor("127.0.0.1:9001")
	b := proxyFor("127.0.0.1:9002")
	route := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("node") == "b" {
			b.ServeHTTP(w, r)
			return
		}
		a.ServeHTTP(w, r)
	})

	http.Handle("POST "+path, authenticate(key, limit(*maxRequests, route)))
	log.Fatal(http.ListenAndServe("127.0.0.1:8080", nil))
}
