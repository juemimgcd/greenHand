# Day 02 · 手写反向代理，走完请求的来回两程

[课程目录](../README.md) · [上一天](../day01/README.md) · [下一天](../day03/README.md)

## 1. 今日学习目标

让 curl 改连 8080，仍能收到 9001 的 JSON。能区分网关收到的请求、网关发出的请求、上游响应和写给调用方的响应，并定位 400 与 502 分别发生在哪一跳。

## 2. 前一天成果回顾

Day 01 的 `chat` 已经可以独立接收 POST。今天原样保留模拟模型，在前面加一个网关进程。调用方只知道网关地址，网关配置决定去哪个服务，这就是本课的反向代理。

## 3. 今日项目架构

```mermaid
flowchart LR
    C[curl] -->|第一条 HTTP 连接| G["8080 · gateway / relay"]
    G -->|第二条 HTTP 连接| U["9001 · upstream / chat"]
```

面向 curl 时，网关是服务端。面向模拟模型时，同一个网关又是客户端。这两个角色使用不同的 HTTP 对象。

## 4. 完整源代码及文件路径

下列文件均在本日目录内。可以直接运行这一份快照。

### [cmd/gateway/main.go](cmd/gateway/main.go)

```go
package main

import (
	"io"
	"log"
	"net/http"
)

const target = "http://127.0.0.1:9001"
const path = "/v1/chat/completions"

var client = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func relay(w http.ResponseWriter, r *http.Request) {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target+r.URL.RequestURI(), r.Body)
	if err != nil {
		log.Printf("构造上游请求: %v", err)
		http.Error(w, "invalid upstream request", http.StatusInternalServerError)
		return
	}
	req.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("连接上游: %v", err)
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
cd day02
go run ./cmd/upstream
```

**终端 B · 网关 8080**

```sh
cd day02
go run ./cmd/gateway
```

终端 C 发送两份正文。成功时有 JSON 头和 `{"reply":"hello"}`，第二次得到上游产生的 400 和 `expected JSON body`。终端 A 应新增两条“收到 POST”。

```sh
gw=http://127.0.0.1:8080/v1/chat/completions
curl -i -H 'Content-Type: application/json' -d '{"prompt":"hello"}' "$gw"
curl -i -H 'Content-Type: application/json' -d '{' "$gw"
```

现在只在 A 按 Ctrl-C，B 保持运行。在 C 重发第一条 curl，预期是 502 和 `upstream unavailable`，B 的日志包含连接 9001 失败的原因。重新执行 A 的启动命令，再发一次就恢复 200。

## 6. 与前一天的代码差异

新增 `cmd/gateway/main.go`。客户端 URL 的端口从 9001 改到 8080。`cmd/upstream/main.go` 和昨天一致，它收到的连接来自网关，仍然根据自己的解码结果决定 200 或 400。

## 7. 完整的请求执行流程

```mermaid
sequenceDiagram
    participant C as curl
    participant G as relay
    participant U as chat
    C->>G: 入站 r，正文尚可读
    G->>U: client.Do(req) 发送出站请求
    U-->>G: resp 状态和响应头就绪
    G-->>C: w.WriteHeader(resp.StatusCode)
    U-->>G: resp.Body 可继续读取
    G-->>C: io.Copy 将正文字节写入 w
```

**启动时**初始化包级 `client`，`main` 注册 `relay` 并监听。**请求时**才创建目标 URL、调用 `Do`、把上游结果写回。收到响应头时，正文可能还在传输。

## 8. 按功能模块进行代码详细分析

| 顺序 | 对象和操作 | 为什么需要它 |
| --- | --- | --- |
| 1 | 用 `r.Method`、`r.URL.RequestURI()`、`r.Body` 组装 `req` | 目的主机固定为 9001，路径和查询串沿用入站值。入站和出站各有一份请求头，正文按读取进度传给出站请求。 |
| 2 | `req.Header.Set` 后执行 `client.Do(req)` | 构造请求只创建内存对象，Do 才触发网络通信。Content-Type 描述转交给上游的正文。`r.Context()` 把该调用与入站请求的寿命关联，下一课会观察其取消行为。 |
| 3 | 检查 err，成功后安排 `resp.Body.Close()` | 连接拒绝时没有可转发的 HTTP 响应，网关写 502。上游回 400 时网络调用成功，400 在 `resp.StatusCode` 中。 |
| 4 | 先设置响应头，再写状态码，最后 `io.Copy(w, resp.Body)` | 如果先写正文，HTTP 层会默认提交 200，再写 400 就晚了。逐段复制可避免把整份响应读入内存。 |

**正文复制途中失败。** 程序记录原始错误并用 `panic(http.ErrAbortHandler)` 通知 HTTP 服务中止这次传输。状态已经提交时再追加一段 502 文本会污染现有正文。普通返回还可能让调用方把部分数据当成完整结果。这个专用值由服务端处理，网关可以继续接请求。

## 9. 新增的 Go 语法、标准库及底层原理

- **多返回值与短声明。** `req, err := …` 同时接收请求和错误，由编译器推断类型。后面的 `resp, err := …` 在同一作用域增加新名字 resp，并给已有的 err 重新赋值。`if _, err := io.Copy(…); …` 中的 `_` 忽略复制的字节数。
- **defer 与资源寿命。** `defer resp.Body.Close()` 安排函数退出时关闭响应体。服务端负责关闭入站正文，出站响应体由读取它的网关负责。读到结尾并关闭，有助于传输器复用连接。
- **客户端和回调。** `&http.Client{…}` 创建配置好的客户端并取地址。`CheckRedirect` 字段接收匿名函数，参数 `via []*http.Request` 是此前请求指针的切片，即可变长度序列。遇到重定向时库调用这个函数，`ErrUseLastResponse` 让网关取得当前响应。把客户端放在包级可让多次请求共享它。
- **两端只需满足接口。** `io.Copy(dst, src)` 持续从 Reader 读、向 Writer 写，直到读完或出错。它顺序消耗正文，不能靠对同一个 Body 再读一遍来重放请求。
- **教学边界。** 手写版只转发本例所需的 Content-Type、状态和正文。即使取得重定向响应，它也没有实现 Location 等响应头的完整转发。Day 04 用标准库代理接手通用 HTTP 细节。

## 10. 常见错误、巩固练习及开源源码参考

**常见错误。** 8080 直接拒绝连接说明 curl 没连上网关。收到 HTTP 502 则说明网关有能力应答，可以去 B 的日志查它连接了哪个地址。

**巩固练习。** 依次用合法 JSON 和损坏的 JSON 直连 9001，再经过 8080。画出四个请求里 `Decode` 的调用位置，解释经过网关的坏正文为什么也会返回 400。核对要点是四次解码都在上游，网关只复制字节。

**源码对照。** 阅读 `doRequest`，从 `relayClient.Do(req)` 向前找客户端的选择，向后找 err 的处理。把“收到错误状态”和“没有收到 HTTP 响应”分别对应到本课的两个分支。[new-api 上游请求](https://github.com/QuantumNous/new-api/blob/81c1fd20efade39a5d5692c8018dfef4cfb30e1d/relay/channel/api_request.go)
