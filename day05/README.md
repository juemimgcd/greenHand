# Day 05 · 在代理访问上游之前验证 API Key

[课程目录](../README.md) · [上一天](../day04/README.md) · [下一天](../day06/README.md)

## 1. 今日学习目标

让缺少或给错凭据的请求停在 8080，正确凭据可以触发 9001，同时让上游看不到调用方的密钥。能解释中间件在启动和请求到达时分别做什么。

## 2. 前一天成果回顾

`proxyFor` 已经返回一个可以处理 POST 的代理，支持普通 JSON、SSE 和等头超时。今天把它传给一个外层 handler，后面的网络传输继续由同一个代理负责。

## 3. 今日项目架构

```mermaid
flowchart LR
    C[curl] --> A["authenticate · 读取入站 Authorization"]
    A -->|缺少或错误| E[401]
    A -->|匹配| P["ReverseProxy · 删除出站 Authorization"]
    P --> U["9001 · chat"]
```

入站头属于客户端和网关之间的约定。出站头由网关发给上游，即便两边的请求正文完全相同，凭据的接收者也可以不同。

## 4. 完整源代码及文件路径

下列文件均在本日目录内。可以直接运行这一份快照。

### [cmd/gateway/main.go](cmd/gateway/main.go)

```go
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
```

### [cmd/gateway/auth.go](cmd/gateway/auth.go)

```go
package main

import (
	"net/http"
)

func authenticate(key string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "invalid API key", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
```

### [cmd/gateway/proxy.go](cmd/gateway/proxy.go)

```go
package main

import (
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

func proxyFor(address string) *httputil.ReverseProxy {
	upstream := &url.URL{Scheme: "http", Host: address}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 2 * time.Second
	return &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(upstream)
			p.Out.Header.Del("Authorization")
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("代理请求 %s: %v", address, err)
			if r.Context().Err() != nil {
				return
			}
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				http.Error(w, "upstream timed out", 504)
				return
			}
			http.Error(w, "upstream unavailable", 502)
		},
	}
}
```

### [cmd/upstream/main.go](cmd/upstream/main.go)

```go
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"
)

type chatInput struct {
	Prompt string `json:"prompt"`
}

func chat(w http.ResponseWriter, r *http.Request) {
	log.Printf("收到 %s %s，来自 %s", r.Method, r.URL.Path, r.RemoteAddr)
	log.Printf("上游收到 Authorization: %t", r.Header.Get("Authorization") != "")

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
	log.Fatal(http.ListenAndServe("127.0.0.1:9001", nil))
}
```

## 5. 启动命令、测试命令与预期结果

各服务终端分别从课程根目录开始执行自己的命令块。保持服务运行，在新开的终端 C 发请求。切换天数时先在原服务终端按 Ctrl-C。

**终端 A · 上游 9001**

```sh
cd day05
go run ./cmd/upstream
```

**终端 B · 网关 8080**

```sh
cd day05
GATEWAY_KEY=local-demo go run ./cmd/gateway
```

在终端 C 执行三次。`GATEWAY_KEY` 配置的是服务端；curl 通过 HTTP 头单独提供自己的凭据。

```sh
gw=http://127.0.0.1:8080/v1/chat/completions
curl -i -H 'Content-Type: application/json' -d '{"prompt":"hello"}' "$gw"
curl -i -H 'Content-Type: application/json' -H 'Authorization: Bearer wrong' -d '{"prompt":"hello"}' "$gw"
curl -i -H 'Content-Type: application/json' -H 'Authorization: Bearer local-demo' -d '{"prompt":"hello"}' "$gw"
```

前两次均为 401，响应头有 `WWW-Authenticate: Bearer`，正文为 `invalid API key`。A 没有收到它们。第三次是 200 和 `{"reply":"hello"}`，A 只增加一次“收到 POST”，并打印“上游收到 Authorization: false”。

## 6. 与前一天的代码差异

新增 `auth.go`；入口从注册 proxy 改为注册 `authenticate(key, proxy)`。`proxy.go` 在改写目的地时额外删除出站 Authorization；上游只记录该头是否存在。客户端现在需要持有 key 才能使用以前的所有网关功能。

## 7. 完整的请求执行流程

```mermaid
sequenceDiagram
    participant C as 调用方
    participant A as authenticate
    participant P as ReverseProxy
    participant U as 上游
    C->>A: POST 与本次请求头
    alt 凭据无效
        A-->>C: 401 + Bearer challenge
    else 凭据有效
        A->>P: next.ServeHTTP(w, r)
        P->>U: 发送移除 Authorization 的副本
        U-->>P: JSON 或 SSE
        P-->>C: 写回同一份响应
    end
```

## 8. 按功能模块进行代码详细分析

1. **启动时取配置。** `os.Getenv("GATEWAY_KEY")` 读取当前进程环境。空值会使程序在监听前退出并打印变量名，否则空配置可能被误当作可接受的凭据。一次读取就足够，认证 handler 之后使用这份值。
2. **启动时接线。** `authenticate(key, proxy)` 返回一个新 handler，内部闭包捕获 key 和 next。此刻没有请求头可检查。注册给路由的是外层 handler，内层的 `next` 指向昨天的代理。
3. **请求时验证。** `r.Header.Get("Authorization")` 读取实际收到的头。样例协议要求精确匹配 `Bearer ` 加 key。失败时先设 `WWW-Authenticate`，再写 401 并立即返回；成功才调用一次 `next.ServeHTTP(w, r)`。`http.Error` 写完不会替你退出函数。
4. **转发时处理另一份头。** `Rewrite` 在 `p.Out.Header` 上调用 `Del`，因此代理仍能处理同一个已鉴权的入站请求，上游收到的副本没有该凭据。把删除放在鉴权之前会让合法调用也失去证明身份的机会。

## 9. 新增的 Go 语法、标准库及底层原理

- **Handler 的接口契约。** `http.Handler` 只要求 `ServeHTTP(http.ResponseWriter, *http.Request)`。`*httputil.ReverseProxy` 已有此方法。普通函数不是方法，`http.HandlerFunc` 是带有 `ServeHTTP` 方法的函数类型；将签名相同的匿名函数转换成它，路由就能用统一的方法调用二者。
- **中间件的组合。** `next http.Handler` 只承诺下一层能处理请求，外层无需知道它怎样创建连接。类似 Python 装饰器，先用配置组装出函数，稍后用每次请求的参数运行它。一次请求的 w 和 r 在内层参数中，多个请求共享的 key 在闭包中。
- **教学边界。** 单个本机演示 key、明文回环 HTTP 和精确字符串比对让每一步容易观察。实际接入还涉及 TLS、凭据轮换、多个调用方及上游自己的凭据。日志只写是否存在，避免将真实密钥留在日志中。

## 10. 常见错误、巩固练习及开源源码参考

**常见错误。** 启动时提示“请设置 GATEWAY_KEY”意味着 B 还没监听。已收到 401 则表明 B 已启动，应检查本次 curl 有没有传完整的 `Authorization: Bearer local-demo`。

**巩固练习。** 给第三次请求加 `?stream=1`，应看到三条事件，再删掉 Authorization 重试，应该立即得到 401。解释为什么两次调用经过相同路由，但只有一次创建出站请求。

**源码对照。** 在路由组里找到 `TokenAuth`，再进入实现找提前结束和继续下一层的位置。对照本课的 `return` 和 `next.ServeHTTP` 即可读懂这段控制流。[new-api 路由组合](https://github.com/QuantumNous/new-api/blob/81c1fd20efade39a5d5692c8018dfef4cfb30e1d/router/relay-router.go) · [new-api 鉴权实现](https://github.com/QuantumNous/new-api/blob/81c1fd20efade39a5d5692c8018dfef4cfb30e1d/middleware/auth.go)
