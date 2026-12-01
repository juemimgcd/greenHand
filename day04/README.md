# Day 04 · 让三秒的 SSE 响应逐条抵达

[课程目录](../README.md) · [上一天](../day03/README.md) · [下一天](../day05/README.md)

## 1. 今日学习目标

让同一个 POST 请求陆续收到“正在”“生成”“回答”。解释为什么首条事件一秒到达、第三条三秒到达，仍然符合网关的两秒超时配置。

## 2. 前一天成果回顾

Day 03 的预算从请求开始一直管到读完正文。流若持续三秒，读第三条事件前就可能中断。今天保留客户端离开时的取消传播，把两秒限制移到等待上游响应头的阶段。

## 3. 今日项目架构

```mermaid
flowchart LR
    C["curl -N"] --> P["8080 · ReverseProxy"]
    P --> T["Transport · 等头与复用连接"]
    T --> H["9001 · chat"]
    H -->|"SSE 帧，逐条 Flush"| P
    P -->|刷新到下游| C
```

网关的 `main.go` 负责接线，`proxy.go` 负责出站配置。上游决定事件格式和生成节奏。代理只需转发字节，无需重新解码 JSON 或 SSE。

## 4. 完整源代码及文件路径

下列文件均在本日目录内。可以直接运行这一份快照。

### [cmd/gateway/main.go](cmd/gateway/main.go)

```go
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
cd day04
go run ./cmd/upstream
```

**终端 B · 网关 8080**

```sh
cd day04
go run ./cmd/gateway
```

终端 C 用相同的请求体比较普通、流式和慢启动三种响应。`-N` 关闭 curl 自己的输出缓冲。

```sh
gw=http://127.0.0.1:8080/v1/chat/completions
curl -i -H 'Content-Type: application/json' -d '{"prompt":"hello"}' "$gw"
curl -iN -H 'Content-Type: application/json' -d '{"prompt":"hello"}' "$gw?stream=1"
curl -iN -H 'Content-Type: application/json' -d '{"prompt":"hello"}' "$gw?slow=1&stream=1"
```

普通请求返回 200 和 `{"reply":"hello"}`。流式请求的响应头包含 `Content-Type: text/event-stream`，三个事件之间各空一行，约在第 1、2、3 秒出现。

```text
data: 正在

data: 生成

data: 回答

```

第三次请求先进入五秒的 slow 分支，约两秒就收到 504 和 `upstream timed out`。它还没进入写事件的循环。

## 6. 与前一天的代码差异

| 昨天 | 今天 | 原因 |
| --- | --- | --- |
| `relay` 自己构造请求和复制响应 | `ReverseProxy.ServeHTTP` 接管，`Rewrite` 设置目标 | 标准库处理逐跳头、状态码、响应体复制及流式刷新。 |
| 每次 `WithTimeout` 限制请求至正文结束 | 共享 Transport 的 `ResponseHeaderTimeout` 限制写完请求后等上游头部的时间 | 数秒长的健康响应可以写完，迟迟不给头部的上游仍返回 504。 |
| 上游返回普通 JSON 或慢 JSON | 额外识别 `stream=1` | 用三条有时间间隔的事件观察第一条何时抵达。 |

普通请求、坏 JSON、无法连接和客户端断开仍沿原有语义处理。超时的作用范围是这一课有意替换的行为。

## 7. 完整的请求执行流程

```mermaid
sequenceDiagram
    participant C as curl
    participant P as ReverseProxy
    participant U as chat
    C->>P: POST ?stream=1
    P->>U: Rewrite 后用 Transport 出站
    U-->>P: 约 1 秒，200 头和第一条事件
    P-->>C: 刷新第一条
    U-->>P: 约 2 秒，第二条
    P-->>C: 刷新第二条
    U-->>P: 约 3 秒，第三条并结束
    P-->>C: 刷新第三条，响应结束
```

## 8. 按功能模块进行代码详细分析

1. **启动时构造代理。** `proxyFor` 创建目标 URL，克隆默认 Transport 并改一项超时。Transport 管理连接、连接池和一次次网络往返。它和代理被各次请求共享；若每个请求都新建一个连接池，会损失跨请求的连接复用。
2. **请求时改写目的地。** `Rewrite` 收到含 `In` 和 `Out` 的 `ProxyRequest`，`SetURL` 把出站目的地主机设为 9001，并按目标 URL 组合路径。此处目标没有额外路径和查询串，原请求的路径和 `stream=1` 可以到达上游。代理让出站请求继承入站取消信号。
3. **上游生成。** `chat` 先解码，再处理 slow，最后按 stream 分支决定输出格式。`fmt.Fprintf` 写入 `data: 内容\n\n`。一个空行标记事件结束；一次网络读取可能只有半个事件，也可能包含几个事件。`ResponseController.Flush()` 让上游把已写字节往下一跳送。写或刷新失败时记录原因并退出生成。
4. **代理转发。** 头部到达后，两秒等头计时已结束。标准库识别 `text/event-stream`，在复制时及时刷新下游，curl 的 `-N` 让人看到抵达时间。客户端离开后，上游可以在下次 `select` 中收到取消，也可能先在写入时发现连接错误。
5. **错误出口。** 取得响应前如果出错，`ErrorHandler` 记录原因。`errors.As` 找到实现 `net.Error` 的内层错误，超时回 504，其余网络错误回 502。已收到的上游 400 走正常转发；流中途断开时，已交付的响应头不能改写。

## 9. 新增的 Go 语法、标准库及底层原理

- **类型断言。** `http.DefaultTransport` 的声明类型是 `http.RoundTripper`，接口只暴露一次 HTTP 往返的方法。`.(*http.Transport)` 取出默认实现的具体指针，才能调用具体类型的 `Clone` 并配置字段。单值断言在具体类型不匹配时会 panic；本程序使用标准库提供且未重新赋值的默认值。克隆后修改只影响这个代理。
- **接口与错误链。** `var timeout net.Error` 先声明接口变量，`errors.As(err, &timeout)` 沿包装链寻找匹配值并写入它。`&&` 短路求值保证匹配成功后才调用 `timeout.Timeout()`。按错误能力区分比匹配错误文本稳定。
- **闭包。** `proxyFor` 返回后，`Rewrite` 仍可使用该次调用创建的 `upstream`，`ErrorHandler` 同样记着 `address`。函数连同它捕获的外部变量构成闭包，类似 JavaScript 的词法作用域。注册函数和执行函数发生在不同时间。
- **切片和遍历。** `[]string{…}` 按顺序存放三个词。`for _, word := range …` 依次取得下标和值，忽略下标。每次循环都给本次等待设置一秒计时。
- **教学边界。** 响应头到达后，上游可能一直没有发出下一条事件，等头超时管不到这段空闲。真实 SSE 网关还要为流空闲多久、允许最长生成多久分别定策略。

## 10. 常见错误、巩固练习及开源源码参考

**常见错误。** `curl -N` 只能影响最后一跳的显示。如果上游没有 Flush、或者中间代理缓冲整段响应，第一条仍会很晚。排查时可把同一条请求的端口换成 9001，比对直连和代理两边的首条时间。

**巩固练习。** 在流式 curl 加 `--max-time 1.5`。预期 C 已看到 200 和第一条事件，随后 curl 以 28 退出，A 停止生成。解释状态码为什么可以成功，而整个传输仍未完成。

**源码对照。** Go 的 `flushInterval` 决定何时向下游刷新；new-api 的 `StreamScannerHandler` 还会逐行读取内容。沿 `scanner.Scan()` 看需要理解模型输出时，处理层放在了哪里。[Go 反向代理实现](https://go.dev/src/net/http/httputil/reverseproxy.go) · [new-api 流读取](https://github.com/QuantumNous/new-api/blob/81c1fd20efade39a5d5692c8018dfef4cfb30e1d/relay/helper/stream_scanner.go)
