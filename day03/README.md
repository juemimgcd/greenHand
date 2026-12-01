# Day 03 · 用 Context 把两秒预算传给出站请求

[课程目录](../README.md) · [上一天](../day02/README.md) · [下一天](../day04/README.md)

## 1. 今日学习目标

分别让网关超时、让客户端先离开、让上游正常做完五秒工作。用 HTTP 状态、curl 退出码和上游日志解释每次究竟是谁先结束了等待。

## 2. 前一天成果回顾

昨天的 `relay` 已经把 `r.Context()` 交给出站请求。curl 离开时，这层关联可以使网关停止访问上游。今天还要表达另一条规则：即使 curl 愿意继续等，网关也只给这次请求两秒。

## 3. 今日项目架构

```mermaid
flowchart LR
    C[curl] --> G["网关入站 Context"]
    G --> D["派生 Context · 最长两秒"]
    D --> T["网关的 HTTP 客户端"]
    T -->|HTTP 连接| U["上游自己的 Context · 等待可中断"]
```

网关的父子 Context 位于同一个进程。上游持有另一个请求的 Context，两边通过网络连接的结束感知取消。

## 4. 完整源代码及文件路径

下列文件均在本日目录内。可以直接运行这一份快照。

### [cmd/gateway/main.go](cmd/gateway/main.go)

```go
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
```

### [cmd/upstream/main.go](cmd/upstream/main.go)

```go
package main

import (
	"encoding/json"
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
cd day03
go run ./cmd/upstream
```

**终端 B · 网关 8080**

```sh
cd day03
go run ./cmd/gateway
```

在 C 依次执行。`-w` 让 curl 在响应结束后打印耗时，`--max-time` 只控制这一次 curl 最多等多久。

```sh
gw=http://127.0.0.1:8080/v1/chat/completions
up=http://127.0.0.1:9001/v1/chat/completions
curl -i -H 'Content-Type: application/json' -d '{"prompt":"hello"}' "$gw"
curl -i -w '\n%{time_total}s\n' -H 'Content-Type: application/json' -d '{"prompt":"wait"}' "$gw?slow=1"
curl -i --max-time 0.5 -H 'Content-Type: application/json' -d '{"prompt":"wait"}' "$gw?slow=1"
curl -i -w '\n%{time_total}s\n' -H 'Content-Type: application/json' -d '{"prompt":"wait"}' "$up?slow=1"
```

| 调用 | C 的结果 | A 的结果 |
| --- | --- | --- |
| 经网关，无 slow | 200，`{"reply":"hello"}` | 直接写回 |
| 经网关，slow | 约两秒收到 504、`upstream timed out` | 提前结束，记录取消 |
| 经网关，curl 只等半秒 | curl 退出码 28，这次没有收到 HTTP 状态行 | 提前结束，记录取消 |
| 直连上游，slow | 约五秒收到 200、`{"reply":"wait"}` | 打印“等待结束，准备写响应” |

## 6. 与前一天的代码差异

`relay` 每次用 `WithTimeout` 从入站 Context 派生子 Context，用它构造出站请求。Do 出错时新增了调用方消失和截止时间到期两个分支。`chat` 解码后新增 `slow=1` 开关，用可以被取消的等待模拟慢模型。普通 JSON 转发、上游 400、连接失败 502 的路径仍保留。

## 7. 完整的请求执行流程

```mermaid
sequenceDiagram
    participant C as curl
    participant G as relay
    participant U as chat
    C->>G: POST ?slow=1
    G->>G: WithTimeout 创建两秒预算
    G->>U: 带子 Context 发起 HTTP 请求
    U->>U: select 等五秒或等取消
    G->>G: 两秒到期，Do 返回错误
    G-->>C: 504 upstream timed out
    U->>U: 对端终止请求，Done 就绪，返回
```

最后两个动作都由取消触发，两个终端的打印次序会受调度影响。如果 curl 在半秒先离开，父 Context 先结束，子 Context 跟着结束，网关也就无需写 504。

## 8. 按功能模块进行代码详细分析

1. **启动。** 与昨天相同，两个 main 各自监听一个端口。此时尚未创建任何请求的两秒计时器。
2. **进入 relay。** `ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)` 取父请求的取消信号，并加上更短的寿命。父级如果更早结束，子级也会结束。`defer cancel()` 让正常的快速请求能提前释放关联资源。
3. **进入 chat。** 上游先解码输入。slow 打开时，`time.After` 提供五秒后可读取的定时通道，`r.Context().Done()` 提供可观察取消的通道。谁先就绪就能执行对应分支。若改用 `time.Sleep`，上游即使发现对端走了，也要睡满五秒才有机会处理。
4. **回到 relay。** 出站 Do 返回错误时，先检查入站 Context 是否已结束。调用方仍在时，`errors.Is(err, context.DeadlineExceeded)` 沿错误链识别本次预算耗尽，返回 504。其他建立请求或连接阶段的错误按代码分别返回 500 或 502。Do 成功后预算仍覆盖读取 `resp.Body`，中途失败沿用昨天的中止响应处理。

## 9. 新增的 Go 语法、标准库及底层原理

- **Context 是接口。** `Done()` 用来等待结束，`Err()` 在结束后说明原因。持有 Context 的代码自行在可停止的位置响应信号。父取消会传给子，调用子级的 cancel 只结束该子树。有 TypeScript 经验时，可以把 Done 类比为监听 AbortSignal，同时注意 Go 的 Context 还携带截止时间。
- **通道与 select。** `<-ch` 表示从通道接收。尚无值且未关闭的通道会让接收方等待；关闭通道会让等待者全部就绪，所以 Done 可用于广播。同一条 goroutine 在 `select` 里等待多个通信事件，若多个分支同时就绪，执行其中一个。这个 select 自身不会为每个分支启动一条 goroutine。
- **并发从哪里来。** goroutine 是由 Go 运行时调度的执行流。HTTP 服务可并发处理多个连接，所以一个 handler 的五秒等待不会暂停整个进程。每次调用有自己的 ctx；把它存成所有请求共用的全局变量会混淆不同请求的寿命。
- **教学边界。** 固定两秒覆盖整次传输。对简短 JSON 很直观，但生成三秒的健康流也会用尽预算。下一天会把“等响应头”和“读流式正文”区分开。

## 10. 常见错误、巩固练习及开源源码参考

**常见错误。** 若用 `context.Background()` 作为出站根，派生的两秒时限仍能生效，但 curl 半秒离开时不会沿这棵树向下取消。若 A 持续工作满五秒，则要同时检查出站 Context 的来源和上游有没有接收 Done。

**巩固练习。** 把 curl 的半秒改为三秒，再经网关访问慢接口。预期是约两秒收到 504。说明为什么 A 的日志可以是 `context canceled`，同时 B 记录 `context deadline exceeded`：前者观察到对端停止通信，后者知道自己的计时器到期。

**源码对照。** 在 `newRelayHTTPClient` 看 `client.Timeout` 的设置条件，比较“客户端配置的统一预算”和本课“每次进入 relay 派生的预算”。[new-api HTTP 客户端](https://github.com/QuantumNous/new-api/blob/81c1fd20efade39a5d5692c8018dfef4cfb30e1d/service/http_client.go)
