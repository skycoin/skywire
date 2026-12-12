# Hypervisor dashboard tour, Chinese

The Chinese text of hv-tour.md, shown when the page language is zh. It keeps
the same `##` ids, in the same order, and the same field names (`Title:`,
`Body (wasm):`, `More:`, `Notice:`), which stay in English because hv-tour.js
reads them. A test fails when the two files disagree on the ids or fields.

## visor-list

Title (wasm): 仪表板，由此标签页提供
Title (native): Hypervisor 仪表板

Body (wasm):
**Hypervisor** 列出它管理的节点，并可打开每一个节点。这里的节点是运行在此标签页中的 wasm 核心，页面也由此标签页提供。无需安装任何东西。关闭标签页即结束该节点，除非已导出其密钥。

Body (native):
**Hypervisor** 列出它管理的节点，并可打开每一个节点。它本身也是一个节点，并持有它所管理节点的密钥。

Notice: 开源软件，不提供担保
Skywire 和 Skycoin 钱包是实验性的开源软件，按原样提供，不附带任何担保。节点自己持有其密钥和币。其他任何人都无法访问或找回它们。

## key

Title: 节点即公钥

Body:
每个节点以一个 66 位十六进制字符的**公钥**命名。没有账户。公钥既是身份也是地址，到该节点的每条连接都以它加密。

Body (wasm):
每个节点以一个 66 位十六进制字符的**公钥**命名。没有账户。公钥既是身份也是地址。其私钥部分保留在此浏览器中。

## label

Title: 标签

Body:
用于一眼认出节点的标签。它保存在此浏览器中，仅用于显示。

## dmsg

Title: dmsg 延迟

Body:
通过 **dmsg** 到该节点的往返时间。dmsg 是每个节点都会加入的加密中继网络。当两个节点之间没有直接连接时，它们通过 dmsg 服务器互相连通。

Body (wasm):
通过 **dmsg** 到该节点的往返时间。dmsg 是每个节点都会加入的加密中继网络。浏览器无法打开原始套接字，因此它通过 **WSS** 和 **WebTransport** 连接 dmsg 服务器。

## transport-counts

Title: 传输

Body:
存活的**传输**数量，即与其他节点的直接连接。节点发现对等节点后数量会增长。直接连接越多，需要中继的流量越少。

## info

Title: 信息

Body:
打开节点时首先显示**信息**页：版本、运行时间、身份，以及它连接的 dmsg 服务器。

## transports

Title: 传输

Body (wasm):
每条直接连接占一行。在浏览器中，这些大多是 WebTransport 和 WebRTC。

Body (native):
每条直接连接占一行：stcpr、sudph、quic 和 dmsg。需要时会对 NAT 进行打洞，使流量走最短路径。

More: 传输类型
- **stcpr** 是 TCP，通过地址解析器找到对端。
- **sudph** 是经过 NAT 打洞的 UDP。
- **quic** 是基于 UDP 的 QUIC。
- **ws** 和 **webtransport** 用于连接浏览器。
- **webrtc** 直接连接两个浏览器。
- **dmsg** 是中继传输。

## routing

Title: 路由

Body:
流量经由这些传输所走的路径。路由可以是**直连**（一跳）、**多跳**（任何一跳都看不到两端）或**多路复用**（同时走多条路径）。路由查找器按需建立路由。

## bandwidth

Title: 带宽

Body:
每个传输随时间发送和接收的数据量。

## apps

Title: 应用

Body (wasm):
此节点运行的应用。在标签页中最有用的是 **skysocks-client-lite**，它把此标签页的网页请求通过一个出口节点发出。它不会打开本地端口。

Body (native):
在这里启动、停止和配置应用：**skysocks** 代理、**VPN** 客户端和服务器，以及 **skychat**。在原生节点上，它们会打开真实的本地端口。

## mail

Title: 邮件

Body:
节点自己的邮箱。邮件发往一个公钥，并通过 dmsg 或 skynet 送达该节点。没有账户，也没有邮件服务器。白名单为空时接受来自任何节点的邮件。

## terminal

Title: 终端

Body (wasm):
此节点内的 shell。在标签页中它是 websh，内置 `skywire` 命令。

Body (native):
运行此节点的机器上的 shell，通过其 pty 连接。

## uptime

Title: 在线时间

Body:
此节点每天保持在线的记录。奖励依据它发放。

## logs

Title: 日志

Body:
节点日志的实时输出。

## visor-settings

Title: 节点设置

Body:
仅针对此节点的设置。整个 Hypervisor 的设置在单独的页面上，位于导览的最后。

## mesh-visors

Title: 网络中的所有节点

Body:
整个网络的可搜索目录，可按国家、版本和传输类型筛选。

## mesh-transports

Title: 网络中的所有传输

Body:
整个网络中的每条直接连接，路由查找器从中选取路径。在大型部署中，此页面需要一段时间才能加载。

## visualizer

Title: 网络图

Body:
传输和路由可视化工具以图形方式显示相同的数据。它们从顶部栏打开。

## services

Title: 服务

Body:
网络所用服务的健康状况：dmsg 发现、传输发现、路由查找器、地址解析器和服务发现。每项都通过 dmsg 探测。

## mesh-uptime

Title: 网络在线时间

Body:
每个节点在 1 天、7 天和 30 天内保持在线的稳定程度。

## rewards

Title: 奖励

Body:
向保持在线且可访问的节点支付的 Skycoin。

## resources

Title: 主机资源

Body:
运行受管理节点的机器的 CPU、内存和磁盘。

## hv-settings

Title: Hypervisor 设置

Body:
密码、语言、主题、刷新频率和标签，适用于此 Hypervisor 管理的所有节点。

## close

Title: 完成

Body (wasm):
以上就是仪表板。它外围的桌面，包括浏览器、shell、文件和身份，在启动器中有自己的导览。本导览可通过 **?** 按钮重新打开。

Body (native):
以上就是仪表板。可通过 **?** 按钮重新打开。
