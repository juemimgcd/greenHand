# Day 06 · 并发请求共用两个名额

[课程目录](../README.md) · [上一天](../day05/README.md) · [下一天](../day07/README.md)

## 1. 今日学习目标

让同一个网关进程在一个十秒窗口内最多放行两次。三个合法请求同时到达时，应当恰好两个抵达上游，一个在网关得到 429。能说明锁该保护哪几行，以及哪一行必须在解锁后执行。

## 2. 前一天成果回顾

`authenticate` 已经把无效调用挡在入口，合法请求直接进入代理。今天在两者之间插入限流器。只有鉴权通过的请求有机会消耗名额，已经放行的请求即使最后收到上游 400 或 504，也已占用名额。

## 3. 今日项目架构

```mermaid
flowchart LR
    C[并发 POST] --> A[鉴权]
    A -->|通过| L["limit · 一把锁，一个固定窗口"]
    L -->|配额已满| E[429]
    L -->|领取名额后解锁| P[代理]
    P --> U[上游]
```

这份状态属于**一个进程中的一个限流器实例**。第一个合法请求开启窗口，十秒后由下一个合法请求开启新窗口。

## 4. 完整源代码及文件路径

下列文件均在本日目录内。可以直接运行这一份快照。

### [cmd/gateway/main.go](cmd/gateway/main.go)

```go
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
	proxy := proxyFor("127.0.0.1:9001")
	http.Handle("POST "+path, authenticate(key, limit(*maxRequests, proxy)))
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

### [cmd/gateway/limit.go](cmd/gateway/limit.go)

```go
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
cd day06
go run ./cmd/upstream
```

**终端 B · 网关 8080**

```sh
cd day06
GATEWAY_KEY=local-demo go run ./cmd/gateway
```

从刚启动的 B 开始，在终端 C 整段执行。先发一个没有 key 的请求，再同时发送三个带 key 的请求。shell 中的 `&` 将命令放到后台，`wait` 等待它们全部完成。

```sh
gw=http://127.0.0.1:8080/v1/chat/completions
curl -sS -o /dev/null -w '%{http_code}\n' -d '{"prompt":"hello"}' "$gw"
chat() {
  curl -sS -o /dev/null -w '%{http_code}\n' -H 'Content-Type: application/json' \
    -H 'Authorization: Bearer local-demo' -d '{"prompt":"hello"}' "$gw"
}
for n in 1 2 3; do chat & done
wait
sleep 11
chat
```

第一行是 401。并发的三行包含两个 200、一个 429，顺序取决于调度。A 此时只收到两次 POST。等待后最后一次是 200，A 再新增一条。`-o /dev/null` 只在客户端丢弃响应正文，`-w` 单独打印状态码。拒绝时的正文为 `rate limit exceeded`。

## 6. 与前一天的代码差异

- 新增 `limit.go`，负责固定窗口、共享计数器和锁。
- `main.go` 从 `authenticate(key, proxy)` 改为 `authenticate(key, limit(*maxRequests, proxy))`，增加启动参数 `-max-requests`，默认 2。传入小于 1 的值会使“最多放行几次”失去本课的正整数含义，因此在启动边界报错。
- `auth.go`、`proxy.go` 和上游沿用昨天的实现。进入代理之后的请求仍能超时、取消或逐条收到 SSE。

## 7. 完整的请求执行流程

```mermaid
sequenceDiagram
    participant A as 已鉴权请求甲
    participant L as 共享窗口
    participant B as 已鉴权请求乙
    participant P as 代理
    Note over L: 假设 used 已经为 1，上限为 2
    A->>L: 加锁，used 从 1 增至 2，解锁
    A->>P: 访问上游，可持续数秒
    B->>L: 加锁，看到 used 等于 2，解锁
    L-->>B: 429，直接结束
```

甲在上游等待响应时，乙仍能很快得到限流结果。如果把网络调用也放进临界区，慢请求会让所有后来者排队等锁。

## 8. 按功能模块进行代码详细分析

1. **启动时创建一份状态。** `limit` 只在 main 中调用一次，闭包捕获 `mu`、`until`、`used` 和上限。若每次请求都调用 limit，新建的计数器永远从零开始，无法累计。
2. **请求时在锁内判断窗口。** `mu.Lock()` 后再读取当前时间。`time.Time` 的零值早于当前时刻，首个请求自然触发重置。`!now.Before(until)` 包含恰好等于终点的时刻，窗口为左闭右开。过期则用当前时刻加十秒得到新的终点，清零 used。
3. **在同一临界区领取名额。** `allowed := used < maxRequests` 后若获准就 `used++`，然后解锁。假如把“读到还剩一个”和“领走一个”拆成两段，两个 goroutine 都可能读到旧值，各自以为自己拿到了最后一个名额。
4. **解锁后处理 HTTP。** allowed 是本次调用的局部结果。拒绝写 429，放行就调用 next，无需继续持锁。不会因为某次上游请求失败而返还名额，这个窗口计算的是网关准入次数。

## 9. 新增的 Go 语法、标准库及底层原理

- **互斥与可见性。** `sync.Mutex` 的零值就是可用的锁。一个 goroutine 持锁时，其他尝试 Lock 的 goroutine 需要等待；先前的 Unlock 与后续取得同一把锁的 Lock 建立同步关系。`used++` 包含读、加、写，而且它与窗口终点共同构成一次决策，只把计数加法换成原子操作仍不能保护整套规则。
- **命令行参数与指针。** `flag.Int` 登记参数并返回 `*int`。`flag.Parse()` 把启动参数解析到那个位置，`*maxRequests` 取出最终整数传给限流器。它是启动配置，不随每次请求改变。
- **窗口边界。** 假设第 0 秒和 9.9 秒均放行，下一次在第 10 秒开始新窗口，第 10.1 秒仍有一个名额。0.2 秒内可以成功三次。固定窗口实现简单，若业务要求任意连续十秒都满足上限，就需要不同的算法。
- **教学边界。** 没有后台计时器，空闲时不做重置。重启服务会清空状态，两个进程也各有自己的名额。面向多个调用方或实例时，还要确定按谁计数、在哪些实例之间共享状态。

## 10. 常见错误、巩固练习及开源源码参考

**常见错误。** 先手动发几次成功请求再做并发实验，当前窗口可能已经用完。等十一秒再整段执行，或在 B 重启网关来获得空窗口。终端 A 中每一条“收到 POST”才代表上游实际执行了一次。

**巩固练习。** 等窗口过期，发一次合法 key 加坏 JSON，再连续发两次正常请求。预期依次为 400、200、429。用这三个状态解释“获准访问上游”和“上游成功处理”的区别。

**源码对照。** 在 `ModelRequestRateLimit` 中找 `subject` 如何由用户和分组构成，再看它如何选择计数方式。本课的一个窗口对应一个进程里唯一的演示 key。[new-api 模型限流](https://github.com/QuantumNous/new-api/blob/81c1fd20efade39a5d5692c8018dfef4cfb30e1d/middleware/model-rate-limit.go)
