# Grafana 与 Prometheus Alertmanager 分组提醒 · WxPusher

三条告警，恢复了两条。手机只显示“已恢复”，就有可能漏掉还在触发的那一条。这个独立适配器把**同一批通知**里的触发数和恢复数分开，发给自己的手机，例如「【磁盘】触发 1 条，恢复 2 条。」

![三条触发、部分恢复、最后一条恢复和截断通知的区别](batch.png)

**使用 Prometheus Alertmanager？** 直接看 [Webhook v4 本机分组演练](ALERTMANAGER.md)。用两个合成告警试出部分恢复和截断的区别，再决定是否开启手机通知。两个来源使用独立路径、端口和设置目录。

## Grafana Webhook v1

Grafana Alerting 用自带的 Webhook 联系点，适配器在同机监听。标准 JSON 可以直接交给适配器。你只需为每个联系点起一个可以公开的别名。原始标签、指标值、注释、面板链接和告警正文都不会转发给 WxPusher。

**适用范围**为自托管 Grafana 的 Webhook v1、Linux 或 macOS、Go 1.23 及以上。两个进程必须在同一个可信的网络命名空间内，Grafana 所在环境需要允许访问本机回环地址。普通的两个独立容器各有自己的回环地址。这里不覆盖 Grafana Cloud、远程转发、集群或公网部署。

## 先花一分钟读懂四种结果

**无需安装 Go 的练习**　下载本仓库的 ZIP 并解压，用浏览器在本地打开 [lab.html](lab.html)。选择「部分恢复」，点一下仍在触发的告警 A，观察提示变化。再切换到「数据截断」，这时能不能断定全部恢复？练习不联网，也不需要填入任何真实信息。

希望直接使用 WxPusher 提供的 Webhook 时，可在控制台选择 Grafana / Alertmanager 解析规则。本项目适用于希望在本机先做统计、只把分组计数和公开别名发出去的场景。
下载并检查源码，在仓库目录运行以下命令。默认用四份合成数据演练，不读取本地凭据，不开端口，也不发消息。

```sh
go run .
```

```text
【演练】触发 3 条，恢复 0 条。
【演练】触发 1 条，恢复 2 条。
【演练】本组恢复 1 条。
【演练】已截断 2 条，当前可见触发 0 条，恢复 1 条。
```

第二行还有一条正在触发。第三行只说明这一批里一条恢复、没有触发，不代表全站健康。第四行有两条被 Grafana 截去，无法断定这两条的状态。不要把四批计数相加，同一条告警可能重复出现。

### 先试一遍，为什么返回 204 手机却没响？

想在填写密码前走一遍请求流程，可以在解压后的仓库目录运行这一条命令。它用内存里的合成请求和模拟响应，不监听端口、不读取你的配置，也不发送通知。

```sh
GOWORK=off GOTOOLCHAIN=local GOPROXY=off go test -count=1 -v -run '^Test(PreviewAndSend|RequestGuards|Results)$' .
```

看最后的 `PASS`，再对照下面三项。详细输出显示测试名称，表中是各项实际检查的结果。

| 测试 | 检查了什么 |
| --- | --- |
| `TestPreviewAndSend` | 同一组「触发 1 条，恢复 1 条」，预览只写终端，模拟受理只提交一次，两者都返回 204。模拟提交失败返回 502 |
| `TestRequestGuards` | 请求路径、方法、鉴权、类型、大小或正文不合要求时，拦在发送之前 |
| `TestResults` | 即使上游返回 HTTP 200，只要收件目标被拒，也不能当作受理成功 |

这一步只核对适配器行为。接下来还要分别确认 Grafana 能连接、手机能收件、规则能路由。

## 连接 Grafana，先在终端预览

1. 用密码管理器生成一个单独的随机接入密码，建议 48 位英文字母和数字。这个密码只用于 Grafana 到适配器的本地请求。用非特权账号在可信的私人终端里执行下列命令。看到隐藏输入提示后粘贴接入密码，**不要输入个人推送令牌**。

```sh
go build -o grafana-wxpusher .
python3 -I save_secret.py bearer
./grafana-wxpusher -listen -alias 磁盘
```

2. 在 Grafana 的 Alerting 下找到 Contact points（部分版本在 Notification configuration 中），新建一个 **Webhook** 联系点。如果有版本选择，请用 Grafana Webhook v1。设置如下。

| 项目 | 填写方式 |
| --- | --- |
| URL | `http://127.0.0.1:9187/grafana` |
| HTTP Method | `POST`，保留默认 JSON 格式 |
| Authentication Header Scheme | `Bearer` |
| Authentication Header Credentials | 只填刚才的独立接入密码，不加 Bearer 前缀，不同时使用 Basic Auth |
| Max Alerts | `0`，不限条数。若单次超过 1 MiB，请调整分组或限制条数 |
| Disable resolved message | 不勾选，保留恢复通知 |
| Custom Payload | 默认留空。需要减少本机请求中的字段时，按下文选择模板 |

3. 确认终端显示“本地预览”，再点联系点的 **Test**，发送测试通知。终端应显示「本地预览 【磁盘】…」。这里的成功仅表示本机预览通过。先不要把正在工作的规则改到这个联系点，否则预览会消耗真实告警，却没有手机提醒。若要试下方的模板，请先保持预览运行。预览结束后用 **Ctrl+C** 停止进程。

### 可选，减少本地 Webhook 的字段

标准请求会把原始告警交给本机进程处理。希望进一步减少传递的字段时，在有 **Custom Payload** 选项的 Webhook v1 里将 [minimal.tmpl](minimal.tmpl) 全文粘到 **Payload Template**，保留 Payload Variables 为空，再测试预览。模板仅保留协议版本、状态、截断数及每条告警的状态。

请勿把 SPT 写进 URL、模板、变量、请求头、导出配置或截图。此处由独立进程管理 SPT，并检查业务响应。Grafana 官方资料可查阅 [Webhook 请求字段与鉴权](https://grafana.com/docs/grafana/latest/alerting/configure-notifications/manage-contact-points/integrations/webhook-notifier/) 和 [通知模板数据](https://grafana.com/docs/grafana/latest/alerting/configure-notifications/template-notifications/reference/)。

## 可选，给自己的手机发第一条

在 [WxPusher 官网](https://wxpusher.zjiecode.com/?utm_source=grafana&utm_medium=integration&utm_campaign=grafana-home&utm_content=guide-home) 了解接收方式，按 [个人推送 SPT 教程](https://wxpusher.zjiecode.com/docs/spt.html?utm_source=grafana&utm_medium=integration&utm_campaign=grafana-spt&utm_content=guide-spt#get) 获取自己的令牌。先确认终端不在录屏，且只有你能操作此主机、联系点和密码管理器。

以下第一条命令会在隐藏提示中读取并保存个人令牌。第二条命令启动后，**发到该端口的合法通知，包括 Test，都会尝试真实推送**。请只用尚未绑定规则的独立联系点，先把别名设为「接入检查」。适配器不会自动区分 Test 与规则通知，同一端口收到的其他合法通知也会使用这个别名。

```sh
python3 -I save_secret.py spt
./grafana-wxpusher -listen -send -alias 接入检查
```

1. 核对启动行写着「已启用实发」，端口与联系点一致，点**一次** Test。实发模式不会像预览那样逐条打印计数。请在手机收件列表里核对「【接入检查】」和时间，别只看弹窗。未收到时先按下文排查，保留现有告警通道。
2. 确认收件后，按 **Ctrl+C** 停止刚才的进程。保留同一个端口和私有文件，换成长期使用的别名再启动。无需再次保存令牌。

```sh
./grafana-wxpusher -listen -send -alias 磁盘
```

3. 确认新进程已启用实发，再把一条非关键规则路由到这个联系点。此时不再点 Test。等规则实际触发、恢复，按批次核对「【磁盘】」和对应的状态。若只收到过「【接入检查】」，先确认规则确实发生过状态变化，再查路由、静默和分组等待。保留原有关键告警通道。

### 下次复用

- 下次要区分另一类告警，在新终端另起实例并设置 `-port 9188 -alias 备份`，对应联系点也改成端口 9188。两个实例使用同一系统账号时，会共用接入密码和收件人。别名只取公开类别，可用 1 至 16 个汉字、英文字母、数字或连字符。请勿填写主机名、客户名或任何秘密。
- 进程需持续运行。暂停前先恢复原通知路由，停止进程。仅在测试联系点上恢复不带 `-send` 的预览模式。每次请求独立处理，无持久队列和跨批去重。Grafana 的重发或重复通知可能导致多次收件。

### 私有文件约定

[save_secret.py](save_secret.py) 是可选的 Python 3 辅助工具，首次新建文件，遇到同名文件停止。也可由自己的密码管理工具写入同样的私有文件。仅在你信任的本机上运行，避免与其他人共享系统账号。同一系统用户仍能读取这些文件。

| 路径 | 权限 | 约定 |
| --- | --- | --- |
| `~/.grafana-wxpusher/` | `700` | 私有目录，由运行进程的用户拥有 |
| `~/.grafana-wxpusher/bearer` | `600` | 独立随机密码，32 至 128 位英数字、下划线或连字符，不能以 `SPT_` 开头 |
| `~/.grafana-wxpusher/spt` | `600` | 仅实发模式需要，单个个人推送令牌 |

文件由同一用户持有，仅一行，不能使用符号链接或硬链接。适配器启动时加载接入密码。更换时需同步更新联系点并重启适配器。手机令牌在实发模式启动时检查，每次发送前重新读取。

## 排查

| 现象 | 先看这里 |
| --- | --- |
| 无法连通 | 进程是否启动，Grafana 和适配器是否共享回环地址。如果环境策略禁止回环 Webhook，请停用此方案，不要放宽安全规则或将端口暴露到公网 |
| 401 | 只在 Credentials 填接入密码，确认令牌类型和前缀没有混用 |
| 400、413、415 | 分别检查 v1 请求结构、1 MiB 请求上限、`application/json` 类型 |
| 502 | 可能是令牌文件无法读取、网络超时或未确认受理。先核实手机是否收到，再决定是否手动重试 |
| Test 成功但没有业务提醒 | 先看终端是否仍处于预览，再看规则路由、静默时段、分组等待及恢复通知选项 |

实发仅向固定 HTTPS 接口提交 SPT、短文本和文本类型。6 秒请求超时，不跟随重定向，不主动重试。只有 HTTP 200、顶层和唯一收件项均返回数值型 `code=1000`，以及存在的 `success` 均为 `true` 时才判定已受理。此时适配器返回 204。预览成功也返回 204，均无法证明实际收件。

## 离线验证

```sh
go test ./...
go vet ./...
python3 -B -m unittest test_save_secret
```

由 WxPusher 团队借助 AI 编写的独立适配器，与 Grafana 官方无隶属关系。测试使用合成请求、内存中的 HTTP 接收器与模拟上游，Go 模板由标准库配合模拟字段执行。未在真实 Grafana 实例中联调，未调用真实推送接口或核实手机收件。
