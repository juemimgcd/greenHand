package main

import (
	"log"
	"net/http"
)

const path = "/v1/chat/completions"

func main() {
	proxy := proxyFor("127.0.0.1:9001")
	http.Handle("POST "+path, proxy)
	log.Fatal(http.ListenAndServe("127.0.0.1:8080", nil))
}
