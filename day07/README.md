# Day 07 · 让一个上游熔断，另一个继续服务

[课程目录](../README.md) · [上一天](../day06/README.md)

## 1. 今日学习目标

在同一个网关后启动 A、B 两个模拟模型。连续两次让 A 失败，观察第三个请求在网关得到 503、B 仍返回 200。五秒后让一个真实请求探测 A，说明并发下怎样避免两个探测同时出发。

## 2. 前一天成果回顾

Day 06 已按“鉴权 → 限流 → 代理”处理请求。今天把最后一层换成“选择节点 → 该节点的代理和熔断器”。入口仍有一个共享窗口，每个节点各自记录失败。这样可以独立回答两个问题：调用方还有名额吗？选中的上游现在可以访问吗？

## 3. 今日项目架构

```mermaid
flowchart LR
    C[curl] --> K[鉴权] --> L[固定窗口限流] --> R[按 node 路由]
    R -->|默认| PA["A 代理和熔断器"] --> A["9001 · 模型 A"]
    R -->|node=b| PB["B 代理和熔断器"] --> B["9002 · 模型 B"]
```

A 和 B 运行同一份上游程序，各自监听不同地址。显式选路使每个请求的目的地可观察，一次请求最多访问一个节点。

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
		Transport: &breaker{base: transport},
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(upstream)
			p.Out.Header.Del("Authorization")
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("代理请求 %s: %v", address, err)
			if errors.Is(err, errOpen) {
				http.Error(w, "circuit open", http.StatusServiceUnavailable)
				return
			}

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

### [cmd/gateway/breaker.go](cmd/gateway/breaker.go)

```go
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
```

### [cmd/upstream/main.go](cmd/upstream/main.go)

```go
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
```

## 5. 启动命令、测试命令与预期结果

各服务终端分别从课程根目录开始执行自己的命令块。保持服务运行，在新开的终端 C 发请求。切换天数时先在原服务终端按 Ctrl-C。

**终端 A · 上游 9001**

```sh
cd day07
go run ./cmd/upstream
```

**终端 D · 第二个上游 9002**

```sh
cd day07
UPSTREAM_ADDR=127.0.0.1:9002 go run ./cmd/upstream
```

**终端 B · 网关 8080**

```sh
cd day07
GATEWAY_KEY=local-demo go run ./cmd/gateway -max-requests 20
```

在 C 定义本课的请求命令。`chat ''` 选默认节点 A，`chat 'node=b'` 选 B。以下熔断实验用 B 终端启动命令中的 `-max-requests 20`，避免六次请求先耗尽入口名额。每次通过鉴权仍正常计入限流窗口。

```sh
gw=http://127.0.0.1:8080/v1/chat/completions
chat() {
  curl -sSN -w 'HTTP %{http_code}\n' -H 'Content-Type: application/json' \
    -H 'Authorization: Bearer local-demo' -d '{"prompt":"hello"}' "$gw?$1"
}
chat 'fail=1'
chat 'fail=1'
chat ''
chat 'node=b'
sleep 6
chat ''
chat ''
```

| 顺序 | C 得到的正文和状态 | 哪个节点有新请求 |
| --- | --- | --- |
| 1、2 | `simulated failure`，503 | 两次都到 A，第二次失败打开 A 的熔断器 |
| 3 | `circuit open`，503 | 都没有，网关在建立连接前拒绝 |
| 4 | `{"reply":"hello"}`，200 | 只有 B |
| 5 | `{"reply":"hello"}`，200 | A 收到冷却后的唯一探测并恢复 |
| 6 | `{"reply":"hello"}`，200 | A 再收到普通请求 |

**用默认配置复核结课成果。** 在网关终端 B 按 Ctrl-C，运行下面一行，保持 A、D 不动。

```sh
GATEWAY_KEY=local-demo go run ./cmd/gateway
```

在 C 连续执行下面三行。第一条通过鉴权、路由到 B，约三秒收到三条 SSE 和 200。第二条返回 200，第三条返回 `rate limit exceeded` 和 429。此窗口内 B 收到两次，A 没有新请求。

```sh
chat 'node=b&stream=1'
chat 'node=b'
chat ''
```

## 6. 与前一天的代码差异

| 模块 | 变化 | 保留的行为 |
| --- | --- | --- |
| 上游 | 读取 `UPSTREAM_ADDR`，默认 9001；加入本地实验开关 `fail=1` | 除故障模拟外，按原顺序处理解码、slow、stream 和 JSON |
| 网关入口 | 分别调用两次 `proxyFor`；`node=b` 选 B，其他值走 A | 外层仍然先鉴权，再扣同一份窗口名额 |
| 出站传输 | 新增 `breaker.go`，每个代理用自己的 breaker 包住原 Transport | 继续剥离 Authorization、限制等头时间、传播取消并转发 SSE |
| 错误出口 | 本地熔断错误映射为 503 和 `circuit open` | 上游真正返回的 503 保留原正文；连接错误与等头超时仍分别映射为 502、504 |

## 7. 完整的请求执行流程

```mermaid
sequenceDiagram
    participant C as curl
    participant G as 鉴权、限流、路由
    participant P as 选中节点的代理
    participant B as 该节点的 breaker
    participant U as 上游
    C->>G: POST 和 key，携带 node
    G->>P: 获准，调用选中代理的 ServeHTTP
    P->>B: Rewrite 后调用 RoundTrip
    alt 冷却中或探测已被占用
        B-->>P: errOpen
        P-->>C: 503 circuit open
    else 可访问
        B->>U: 解锁后调用 base.RoundTrip
        U-->>B: 响应头，或传输错误
        B->>B: 锁内核对轮次并记账
        B-->>P: 原响应或错误
        P-->>C: 转发状态和正文，或写 502 / 504
    end
```

上图从成功通过入口的请求画起。凭据错误会先返回 401；名额用尽会先返回 429。通过入口后，即使熔断器本地拒绝了请求，也已经消耗一个限流名额。

## 8. 按功能模块进行代码详细分析

1. **启动时建立两份状态。** 每次 `proxyFor(address)` 都创建一个 `&breaker{base: transport}`。A 和 B 因而分别拥有连接池、锁、连败数和冷却时间。`route` 是 handler 闭包，持有两份代理，依据每次请求的查询参数做选择。
2. **出发前取得许可。** `RoundTrip` 在锁内查看 `probing` 和 `retryAt`。有人探测或冷却还没到期，就解锁、关闭自己接手的请求体并返回 `errOpen`。否则，非零且已到期的 retryAt 表示本次是探测，先把 probing 设为 true。所有获准请求都记下当前 `generation`，然后解锁。
3. **在锁外访问网络。** `base.RoundTrip(r)` 返回响应头或传输错误。连通上游且收到 HTTP 503 时，Go 返回的可以是 `resp.StatusCode == 503` 且 `err == nil`。连不上端口、等头超时才是传输错误。把网络等待放在锁外，才能允许其他普通请求并发进行。
4. **回来后判断结果是否属于本轮。** 加锁比较 generation；旧请求仍收到自己的结果，但不更新当前状态。比如请求甲先出发、等一秒才拿到流的响应头；期间另两次快速失败已打开熔断器。若甲的旧 200 清除了冷却，刚打开的熔断器就会错误地放行。每次打开都增加轮次，消除这种影响。
5. **按响应头记账。** 本轮请求先释放探测位置。调用方主动取消就跳过记账；若它是探测，另一个请求还能获得探测机会。传输成功且状态小于 500 时清零连败和冷却。普通请求连续失败两次，或探测自身失败一次，都会从当前时刻再冷却五秒。流在收到 200 头时已记成功，之后中断不会追记失败。
6. **写回客户端。** 原响应正常交给代理复制。`errOpen` 由 ErrorHandler 识别后写本地 503。因此区分两种 503 需要看正文和上游日志；单看状态码不足以判断请求走到了哪里。

## 9. 新增的 Go 语法、标准库及底层原理

- **指针接收者。** `func (b *breaker) RoundTrip(…)` 给 breaker 指针定义方法，b 指向选中节点的同一份状态。若使用值接收者，就会复制状态及其互斥锁，不能让并发请求协调同一轮判断。
- **组合传输器。** `http.RoundTripper` 要求一次 `RoundTrip(*http.Request) (*http.Response, error)`。`*breaker` 满足它，又用 `base http.RoundTripper` 保存内部实现，因此能在实际往返前后各做一段工作。相比包装 ResponseWriter，传输层能直接看到上游状态或传输错误，无需接管 SSE 写入。
- **哨兵错误。** `errors.New` 在包初始化时创建唯一的 `errOpen`，`errors.Is` 按错误身份识别它。这样本地拒绝与远端服务产生的相同状态码可以由不同路径处理。
- **三态如何由字段表示。** 正常闭合时 retryAt 为零；打开后 retryAt 指向可重试的时刻；时间到且获准一条真实请求后 probing 为 true，此时半开。没有后台探测器。`time.Time{}` 构造时间零值，`IsZero()` 用于区分“从未设置冷却”和“冷却已到期”。

```mermaid
stateDiagram-v2
    [*] --> Closed
    Closed --> Open: 连续两次失败
    Open --> HalfOpen: 冷却到期后首个请求抵达
    HalfOpen --> Closed: 探测收到小于 500 的响应
    HalfOpen --> Open: 探测失败，重新冷却
    HalfOpen --> Open: 客户端取消，可立即再探测
```

**教学边界。** 这里按响应头、按单进程内的连续失败次数判断，只按查询参数手选节点。实际模型路由还可能按模型适配性、渠道状态选择，并考虑重放 POST 是否会重复生成或计费。本例不会自动改投另一个节点。

## 10. 常见错误、巩固练习及开源源码参考

**常见错误。** 预期 503 却看到 429，说明请求先耗尽了第六天的名额。A 和 B 的熔断状态独立，两者仍共享限流窗口。`go run ./cmd/gateway/main.go` 只编译一个文件，无法包含同包的 breaker、代理与中间件；启动时按目录运行。

**练习一 · 旧结果能否提前恢复 A？** 在终端 B 按 Ctrl-C，用第 5 节的 `-max-requests 20` 命令重新启动网关，C 保留 chat 函数。执行下面的并发实验。先发出的流仍会得到三个词和 200，最后一条普通请求应得到 `circuit open`。B 日志中的“旧结果”表明第一次流的响应头回来时已经跨轮。若本机启动 curl 的调度间隔较大，以日志中的实际抵达顺序为准。

```sh
chat 'stream=1' &
old_pid=$!
sleep 0.2
chat 'fail=1'
chat 'fail=1'
wait "$old_pid"
chat ''
```

**练习二 · 冷却结束时有几个探测？** 紧接练习一运行。两个流请求中，一个得到 `circuit open` 和 503，另一个收到三条事件和 200。它们只让 A 新增一条“收到 POST”；最后一条普通请求再新增一条，返回 200。`$!` 保存上一个后台命令的进程号，`wait` 等它真正结束。

```sh
sleep 6
chat 'stream=1' &
probe_pid=$!
chat 'stream=1'
wait "$probe_pid"
chat ''
```

**练习三 · 失败的探测。** 再发两次 `chat 'fail=1'` 打开 A，等六秒再用同一条故障请求探测，接着立刻发 `chat ''`。最后两次分别是上游 `simulated failure` 和网关 `circuit open`。A 只收到探测请求。

**源码对照。** 在 `ShouldDisableChannel` 看真实项目如何分类错误，在 `SelectChannelForRequest` 看路由选择的输入。它们让你比较哪些故障应影响渠道、选择下一渠道需要哪些信息。本课的“两次、五秒、单探测”是教学参数。[new-api 渠道状态](https://github.com/QuantumNous/new-api/blob/81c1fd20efade39a5d5692c8018dfef4cfb30e1d/service/channel.go) · [new-api 渠道选择](https://github.com/QuantumNous/new-api/blob/81c1fd20efade39a5d5692c8018dfef4cfb30e1d/service/channel_select.go)
