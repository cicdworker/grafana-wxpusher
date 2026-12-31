# Prometheus Alertmanager 分组提醒

两台测试机同时触发相同告警。第一台恢复时，手机该显示什么？

> 【演练】触发 1 条，恢复 1 条。

只看「恢复」就容易漏掉另一台。这个适配器在本机接收 Alertmanager 的标准 **Webhook v4**，只向自己的 WxPusher 发送公开别名和这一批的计数。标签、主机名、指标值、注释、链接和原始内容都留在本机。可以在没有账号时把下面的演练跑完。

适用于受信任的单机、Linux 或 macOS、Go 1.23 及以上。Alertmanager 和适配器需要共享网络命名空间，且允许访问回环地址。分别使用两个普通容器时，它们的 `127.0.0.1` 不互通。不要为此放宽网络策略或开放公网端口。只支持一个人接收。独立适配，不是 Alertmanager 的内置接收器。

## 方法一，先看显示效果

审阅本版源码，在解压后的目录运行。需要本机已有 Go 工具链。适配器没有第三方 Go 依赖。

```sh
GOWORK=off GOTOOLCHAIN=local GOPROXY=off go build -o grafana-wxpusher .
./grafana-wxpusher -source alertmanager
```

上面的命令只打印四个预设例子，不启动服务，也不读取个人设置。二进制文件名沿用原来的 Grafana 适配器。省略 `-source alertmanager` 会使用 Grafana v1。

## 方法二，在本机看 Alertmanager 怎样分组

准备 Python 3.9+，并从 [Prometheus 的 Alertmanager v0.35.1 发行页](https://github.com/prometheus/alertmanager/releases/tag/v0.35.1)选择与系统、架构一致的包，核对校验值和来源后解压。以下示例假设站在适配器源码目录，已核验的 `alertmanager` 和 `amtool` 放在相邻目录 `../am/`。按实际路径替换。

用个人测试机和普通用户运行，先审阅[演练脚本](preview_alertmanager.py)和[临时路由](alertmanager-preview.yml)。脚本在临时目录启动两个进程，只监听本机回环地址，使用随机的本地接入密码。临时 Alertmanager 的 API 没有身份验证，不要在多人共享环境运行。脚本不使用已有实例，不读取 SPT，也没有开启实发的选项。正常退出时停止两个进程并清理临时目录。

```sh
../am/amtool check-config alertmanager-preview.yml
python3 -I -B preview_alertmanager.py ./grafana-wxpusher ../am/alertmanager
python3 -I -B preview_alertmanager.py ./grafana-wxpusher ../am/alertmanager --truncate
```

第一条检查演练配置。第二条把两条同名的合成告警交给临时 Alertmanager，另外一条不同名称的告警被分到空接收器。你会依次看到下面三行。

```text
本地预览 【演练】触发 2 条，恢复 0 条。
本地预览 【演练】触发 1 条，恢复 1 条。
本地预览 【演练】本组恢复 1 条。
```

最后一行只包含最后恢复的那条。前一次已报告恢复的条目不会在本例的下一批里重复计数。不要把三行相加，也不要据此推断所有服务健康。

第三条命令单独演练 `max_alerts: 1`，只让一条告警进入 Webhook。你会看到「已截断 1 条，当前可见触发 1 条，恢复 0 条」。如果可见条目全已恢复，但仍有截断，就回到面板查看余下的条目。

**为什么有时只收到第一条？** 如果测试时把两条告警的开始时间都写成一分钟前，而 `group_wait` 只有 1 秒，[Alertmanager 可以立刻发出第一批](https://github.com/prometheus/alertmanager/blob/v0.35.1/dispatch/dispatch.go)。这次演练用当前时间作为开始时间，给同批告警留出分组时间。如果遇到超时或结果不符，先核对本机负载、版本与演练文件。演练脚本会拒绝内容被改过的路由文件。

## 接到独立测试实例，先预览

**不要将演练用的整个 YAML 覆盖到现有配置。** 它为合成告警专门设计，会丢弃其他告警。下方只是一项接收器示例。保留现有告警通道，用你能控制的独立测试规则，单独验证路由。

1. 使用密码管理器生成一个全新的随机接入密码，建议 48 位英文字母和数字。它仅用于本机两个进程间的鉴权。另为 Alertmanager 用户保管一份只含该密码的纯文本文件，限制读取权限。它和个人令牌是两个不同的值。不要把个人令牌交给 Alertmanager。
2. 在适配器账号下运行以下命令。隐藏输入时粘贴刚生成的本地接入密码。辅助工具只创建文件，遇到已有文件会停止。不要把输入写在命令行。

```sh
python3 -I -B save_secret.py bearer alertmanager
./grafana-wxpusher -source alertmanager -listen -alias 演练
```

3. 确认终端显示「本地预览」和 `http://127.0.0.1:19187/alertmanager`。在测试实例的 `receivers` 列表中单独增加以下一项。把 `credentials_file` 换成 Alertmanager 自己的密码文件的绝对路径。不要给它额外开放适配器的私有目录。

```yaml
- name: local-counts
  webhook_configs:
    - url: http://127.0.0.1:19187/alertmanager
      send_resolved: true
      max_alerts: 0
      http_config:
        follow_redirects: false
        authorization:
          type: Bearer
          credentials_file: /replace/with/alertmanager/local-bearer
```

4. 配置一条仅匹配测试规则的子路由，选择 `local-counts`。请检查匹配顺序、分组字段、等待时间以及现有接收器是否仍会收到告警。用 `amtool check-config` 核对完整的测试文件。按测试实例的管理方式生效后，用合成告警检查触发和恢复。成功时预览端返回 204，终端显示计数，手机不会收到推送。

## 只在准备好时开启个人通知

用 Ctrl+C 停止适配器的预览进程。打开 WxPusher 客户端，在「我的 → SPT」取得自己的个人推送令牌。在可信的私有终端中运行第一条命令，按隐藏提示输入。第二条命令有 **`-send`**，启动后每个合法请求都会尝试发送。

```sh
python3 -I -B save_secret.py spt alertmanager
./grafana-wxpusher -source alertmanager -listen -send -alias 演练
```

只在独立测试实例上触发一次无敏感内容的练习，再让它恢复。到客户端消息列表核对文字和时间。确认备用通道、实际收件和规则范围后再考虑日常使用。停用时先将测试路由切回原来的接收器，确认可用，再停止适配器。

- **收件边界**　适配器仅向固定 HTTPS 功能接口发送 SPT、文本类型、公开别名和计数短句。单次请求超时 6 秒，不跟随跳转。HTTP 200、服务和唯一收件目标都确认受理后返回 204。受理不保证手机弹窗。未确认时返回 502，Alertmanager 可能重试，重复告警也可能再次通知。先查收件，再决定是否重发。
- **本地数据**　Webhook 原始告警会进入本机进程。只用标准 JSON，不套用 Grafana 自定义模板。请求上限 1 MiB，超过时返回 413。请调整分组或限制条数。接入密码和个人令牌分别放在 `~/.alertmanager-wxpusher/bearer` 和 `~/.alertmanager-wxpusher/spt`，目录权限 700、文件 600，不加密，勿共享系统账号、日志、备份和截图。请勿使用真实主机名作为公开别名。
- **快速排查**　401 先查两端接入密码和 Bearer 格式，404 查路径与来源，400 查 v4 结构和截断数字段。只收到触发时，先查 `send_resolved`、路由与静默状态。详细字段见 [Prometheus 官方配置说明](https://prometheus.io/docs/alerting/latest/configuration/#webhook_config)。

使用 AI 辅助开发和测试，为自有软件提供独立适配。使用 macOS arm64 上的 Alertmanager 0.35.1 和合成样本做了本地 Webhook 联调，发送部分只用模拟回执，未验证真实推送或手机收件。

## English

Use `-source alertmanager` for the standard Alertmanager v4 webhook. The default remains Grafana v1. Build the adapter and run the two Python examples above on a trusted single-user machine to see grouped firing, partial recovery, full recovery and truncation. Both examples run a temporary loopback-only instance with synthetic data and no personal token. Never load the lab configuration into a live instance. It discards unrelated alerts.
