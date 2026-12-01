# 用 Go 标准库写 Agent 网关 · 七天课程

第一天，给本机模拟模型发一条 `{"prompt":"hello"}`，收到 `{"reply":"hello"}`。第七天，同一条请求可以带着 API Key 进入网关，经限流、选路和熔断判断，到达两个上游中的一个，也可以逐条收到 SSE 事件。整个过程用 Go 标准库和 curl 就能观察。

如果你写过 Python、Java 或 TypeScript，可以直接从 [Day 01 的完整程序和第一条请求](day01/README.md) 开始。每篇先给当天的完整源码，再给运行命令和预期结果，随后按执行顺序拆解。练习集中在章末。

## 七天导航

| 当天 | 这一课亲手观察什么 | 程序入口 |
| --- | --- | --- |
| [Day 01 · HTTP 与 JSON](day01/README.md) | 相同路径分别返回 200、400、405，区分路由和解码错误 | [上游](day01/cmd/upstream/main.go) |
| [Day 02 · 手写反向代理](day02/README.md) | 客户端改连 8080，区分上游返回的 400 和网关生成的 502 | [网关](day02/cmd/gateway/main.go) |
| [Day 03 · Context 与取消](day03/README.md) | 比较客户端半秒、网关两秒、上游五秒这三个时钟 | [网关](day03/cmd/gateway/main.go) |
| [Day 04 · SSE 与标准库代理](day04/README.md) | 等头上限两秒，三秒的健康流仍能逐条读完 | [代理](day04/cmd/gateway/proxy.go) |
| [Day 05 · 中间件与 API Key](day05/README.md) | 错误凭据止于 401，正确凭据通过且不会出现在上游 | [鉴权](day05/cmd/gateway/auth.go) |
| [Day 06 · 并发安全与限流](day06/README.md) | 同时争抢两个名额，第三个请求得到 429 | [限流](day06/cmd/gateway/limit.go) |
| [Day 07 · 熔断与多上游路由](day07/README.md) | A 连败后本地返回 503，B 继续工作，冷却后只放行一次探测 | [路由组装](day07/cmd/gateway/main.go) · [熔断](day07/cmd/gateway/breaker.go) |

## 第一次运行

使用 Go 1.22 或更高版本、curl 和支持下列命令的 shell（如 zsh 或 bash）。课程用到 Go 1.22 引入的“方法 + 路径”路由模式。根目录的模块声明适用于全部学习目录。[模块声明](go.mod) · [Go 1.22 路由说明](https://go.dev/doc/go1.22)

在 `greenHand` 根目录打开终端 A，运行下面两行，保持服务在前台。

```sh
go version
go run ./day01/cmd/upstream
```

另开终端 C 发送请求。看到 `HTTP/1.1 200 OK` 和 `{"reply":"hello"}` 就完成了第一天的首次验证。

```sh
curl -i -H 'Content-Type: application/json' -d '{"prompt":"hello"}' \
  http://127.0.0.1:9001/v1/chat/completions
```

`go run` 会编译并启动一个持续监听的进程，因此终端 A 暂时没有新的命令提示符。切换到下一天前，在自己启动的每个服务终端按 Ctrl-C，释放同一组端口。各章的启动块都从根目录起步，切换目录后再按**包目录**运行，Go 会把同包文件一起编译。

## 如何读这些快照

- `day01` 至 `day07` 分别保存当天结束时的完整程序。进入任一天都可以直接启动；多个快照只共享根目录的模块声明，各天的 Go 源码互不导入。
- **终端 A** 始终运行 9001 上的模拟模型；**B** 从第二天起运行 8080 上的网关；**C** 发送 curl；**D** 只在第七天运行 9002 上的第二个模型。`GATEWAY_KEY=local-demo` 是课程的本机示例值。
- **比较前后两天**时，先看各章第 6 节。Day 04 改变了超时覆盖的阶段；Day 05 开始要求有效凭据；Day 06 开始按窗口计数；Day 07 在入口限流之后增加节点级熔断。
- 上游回显和 `slow`、`stream`、`fail` 参数用于产生可重复观察的结果。这里没有接入真实模型，`/v1/chat/completions` 也只实现本课列出的请求格式。各章末尾用固定版本的 new-api GitHub 源文件对照真实项目的相应位置。

## 整仓检查

在 `greenHand` 根目录运行。首行正常时没有输出，后两行成功时退出码均为 0。每章第 5 节提供实际 HTTP 请求及可观察的结果。

```sh
gofmt -l .
go build ./...
go vet ./...
```
