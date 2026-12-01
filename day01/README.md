# Day 01 · 让一个 Go 函数接住 HTTP 请求

[课程目录](../README.md) · [下一天](../day02/README.md)

## 1. 今日学习目标

把 `{"prompt":"早上好"}` 发给本机的模拟模型，收到 `{"reply":"早上好"}`。能指出一次调用中谁匹配路由、谁把字节解码成字段，以及响应的 200 在哪里提交。

## 2. 前一天成果回顾

从零开始。只要能读懂其他语言里的函数、对象和条件判断，就可以运行第一天。这里用回显模拟模型输出，输入和输出的关系一眼就能核对。

## 3. 今日项目架构

```mermaid
flowchart LR
    C["终端 C · curl"] -->|"POST /v1/chat/completions"| M["9001 · Go HTTP 路由"]
    M --> H["chat · 解码 prompt，编码 reply"]
    H -->|"HTTP 响应"| C
```

只有一个 Go 进程。`127.0.0.1` 指本机，`9001` 是进程监听的端口，`/v1/chat/completions` 是 HTTP 路径。curl 可以在另一个终端访问它。

## 4. 完整源代码及文件路径

下列文件均在本日目录内。可以直接运行这一份快照。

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
cd day01
go run ./cmd/upstream
```

在终端 C 依次执行。`-i` 显示状态行和响应头，`-d` 提供正文并让 curl 使用 POST。

```sh
up=http://127.0.0.1:9001/v1/chat/completions
curl -i -H 'Content-Type: application/json' -d '{"prompt":"早上好"}' "$up"
curl -i -H 'Content-Type: application/json' -d '{' "$up"
curl -i "$up"
```

| 请求 | curl 收到 | 终端 A |
| --- | --- | --- |
| 含 prompt 的 POST | 200，`Content-Type: application/json`，正文 `{"reply":"早上好"}` | 一行“收到 POST” |
| 只有左花括号的 POST | 400，`expected JSON body` | 记录解码失败的具体原因 |
| 同路径 GET | 405，响应头包含 `Allow: POST` | 路由层直接应答，chat 没有新日志 |

## 6. 与前一天的代码差异

今天建立后续六天共同使用的 HTTP 约定。客户端负责序列化输入，模拟模型负责读取 prompt 和返回 reply。之后加入网关，这条成功请求仍能使用。

## 7. 完整的请求执行流程

```mermaid
sequenceDiagram
    participant C as curl
    participant M as ServeMux
    participant H as chat
    C->>M: POST 路径 + 请求头 + JSON 字节
    M->>H: chat(w, r)
    H->>H: Decode 把 prompt 写进 input
    alt 解码成功
        H-->>C: Content-Type + 200 + reply
    else 解码出错
        H-->>C: 400 + expected JSON body
    end
```

**启动时**注册一次方法和路径，随后进程阻塞在 `ListenAndServe`。**每次请求**都有自己的 `r`、`w` 和 `input`。handler 返回结束这次响应，监听服务继续接收后续请求。

## 8. 按功能模块进行代码详细分析

1. **入口与路由。** `package main` 和无参数的 `func main()` 组成可执行程序的入口。`import` 引入标准库。`HandleFunc` 接收函数值 `chat`，没有括号意味着把将来要调用的函数交给路由。`ListenAndServe` 的第二个参数为 `nil`，使用默认路由表。监听失败时才会执行外层的 `log.Fatal`，终端会显示端口等具体原因。
2. **读取输入。** `r.Body` 按顺序提供字节，`json.NewDecoder(r.Body)` 把它接到 JSON 解码器。`var input chatInput` 先创建一份零值结构体，`Decode(&input)` 将结果写到这份变量里。若在日志中先读完整个请求体，解码器就只能读到结尾。
3. **处理错误。** `if err := …; err != nil` 先执行操作，再判断结果。Go 用 `error` 返回错误，`nil` 表示没有错误。解码失败时日志保留原始原因，`http.Error` 给客户端写 400 和一行说明，`return` 结束本次 handler。
4. **写回结果。** `map[string]string{"reply": input.Prompt}` 类似 Python 的字符串字典。`Encode` 把映射编码为 JSON 并写一个换行。先设置 Content-Type，第一次写正文时 HTTP 层自动提交 200。写失败可能意味着客户端已经断开，这时日志比尝试再写一个错误状态更合适。

## 9. 新增的 Go 语法、标准库及底层原理

- **结构体、字段可见性与标签。** `type chatInput struct` 声明有固定字段的类型。大写开头的 `Prompt` 对其他包可见，`encoding/json` 才能设置它。字段后的反引号包着标签 `json:"prompt"`，把外部名字和 Go 字段名对应起来。没有输入的字符串字段保持零值 `""`。
- **指针。** 函数参数按值传递。类型中的 `*http.Request` 表示保存请求地址的指针，`r.Method` 会通过该地址访问字段。表达式里的 `&input` 取得变量的地址，解码器因此能修改调用方的变量。直接传 `input` 会得到“不能写入非指针”的解码错误。传递指针本身仍然是按值复制那个地址。
- **接口。** `http.ResponseWriter` 描述 `Header`、`WriteHeader`、`Write` 这组方法，HTTP 服务提供具体实现。Go 按方法签名隐式满足接口，可以类比 TypeScript 的结构化类型。JSON 编码器只要求目的地会 `Write`，所以同一个 `w` 可以直接交给它。`r.Body` 同样满足解码器需要的 `io.Reader`。
- **教学边界。** 这里读取第一个 JSON 值，`{}` 会得到空 reply。一次成功的 `Decode` 也不能证明正文后面没有其他内容。真实模型入口还需要约定必填字段、请求体大小和多余数据的处理方式。

## 10. 常见错误、巩固练习及开源源码参考

**常见错误。** 浏览器地址栏默认发 GET，看到 405 说明服务已经接到了请求。`address already in use` 则发生在启动阶段，通常是上一次启动的终端 A 还在监听。切换课程前在自己的服务终端按 Ctrl-C。

**巩固练习。** 用 `{}` 和 `{"prompt":42}` 分别替换成功命令中的正文。前者应返回 200 和空字符串，后者返回 400。再向同一地址发 GET，观察上游日志，解释为什么这次没有解码错误。

**源码对照。** 在 new-api 的 `httpRouter.POST("/chat/completions", …)` 找到这个路径如何进入实际控制器，再往上找到 `/v1` 分组。这里值得对照的是方法、路径和函数之间的关系。[new-api 路由注册](https://github.com/QuantumNous/new-api/blob/81c1fd20efade39a5d5692c8018dfef4cfb30e1d/router/relay-router.go)
