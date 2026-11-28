# OpenGV-go 项目结构与命名规范

## 目录结构

```
OpenGV-go/
├── cmd/                       # 可执行入口（每个子目录一个 main 包，目录名 = 二进制名）
│   ├── opengv/                # OpenGV 桌面客户端（产物 bin/OpenGV.exe）
│   ├── ogv-accountd/          # 账号、设备目录、Web-ID 与管理后台服务
│   ├── ogv-host/              # 独立被控端（局域网 / 无界面场景）
│   ├── ogv-invitesignal/      # 网页邀请会合（信令）服务
│   ├── ogv-webcontroller/     # 局域网网页控制端
│   ├── ogv-castpreview/       # 投屏预览工具
│   ├── ogv-p2pcheck/          # P2P 连通性诊断
│   ├── ogvctl/                # 命令行管理工具
│   └── benchmark-encode/      # 编码性能基准
├── internal/                  # 私有库（仅限本模块引用）
│   ├── account/               # 账号服务端与客户端：注册/登录/设备目录/Web-ID
│   ├── accountsession/        # 本机登录会话的加密持久化
│   ├── castpair/ castpreview/ # 投屏配对与预览
│   ├── codec/ media/          # 视频编解码、屏幕采集与呈现
│   ├── desktopui/             # 桌面客户端界面（页面、对话框、会话工具）
│   ├── deviceprofilecollector/# 设备画像采集
│   ├── host/ view/            # 被控端核心与其本地窗口
│   ├── hostedinvite/ invitesignal/ # 网页邀请：被控端流程与信令服务
│   ├── ident/ trust/          # 设备标识与信任模型
│   ├── logx/ svc/ winapi/     # 日志、系统服务、Windows API 封装
│   ├── mediapref/ messagestate/ # 偏好与消息状态持久化
│   ├── nat/ proto/            # NAT 穿透与线协议
│   ├── singlefile/            # 单实例与文件通道
│   └── webinput/ webnative/   # 网页输入映射与网页原生会话
├── web/hosted-invite/         # 网页主控端源文件（发布白名单见 tools/hosted_viewer_assets.py）
├── deploy/                    # 部署配置（桌面端 profile、EdgeOne 头、服务模板）
├── dist/                      # 发布产物（见 dist/README.md）
├── docs/                      # 设计文档和协议规范
├── reports/                   # QA 验收报告和截图
├── tools/                     # 构建 / 打包 / 验证脚本
├── _archive/                  # 历史产物（Go 工具链忽略以 _ 开头的目录）
├── bin/                       # 本地构建输出（不入 VCS）
└── go.mod                     # module opengv
```

## 命名规范

| 类别 | 规则 | 示例 |
| ---- | ---- | ---- |
| 模块 | 简短、全小写 | `module opengv` |
| cmd 子目录 | `cmd/<二进制名>`，小写连字符；产品主程序用产品名 | `cmd/opengv`、`cmd/ogv-accountd` |
| internal 包 | 全小写单词、无下划线和数字后缀；包名 = 目录名 | `desktopui`、`hostedinvite` |
| 导出标识符 | MixedCaps，首字母缩写全大写 | `RequestWebID`、`DeliverWebID` |
| 测试 | `Test<被测对象><场景>`，文件 `<被测文件>_test.go` | `TestWebIDDeliveryRoundTrip` |
| 发布产物 | `ogv-<组件>-<os>-<arch>`；桌面端为 `OpenGV.exe` | `ogv-invitesignal-linux-amd64` |

## 已完成的整理

- `internal/ui2` → `internal/desktopui`：去掉历史数字后缀，包名表达职责。
- `cmd/ogv-client2` → `cmd/opengv`：主程序目录与产品名、产物 `OpenGV.exe` 一致。
- 旧版单文件客户端 `cmd/ogv-client` 已移入 `_archive/cmd-ogv-client-legacy`，消除双版本歧义。
- 空目录 `internal/filexfer` 已删除（文件传输实现位于 `cmd/opengv` 与 `internal/singlefile`）。
- 无法编译、无人引用的 `tools/accountd` 原型已归档；管理后台由 `internal/account` 提供。
- 全部 Go 源码经 `gofmt` 格式化，`go vet ./...` 无告警。

## DDD 视角

| 领域 | 包 |
| ---- | -- |
| 账号与身份 | `internal/account`, `internal/accountsession`, `internal/ident`, `internal/trust` |
| 媒体传输 | `internal/media`, `internal/codec`, `internal/castpair`, `internal/castpreview` |
| 网络 / NAT | `internal/nat`, `internal/proto` |
| 协作邀请 | `internal/hostedinvite`, `internal/invitesignal`, `web/hosted-invite` |
| 被控端 | `internal/host`, `internal/view` |
| 桌面界面 | `internal/desktopui`, `internal/winapi` |
| 网页端 | `internal/webnative`, `internal/webinput` |

`internal/desktopui` 不发起网络请求，通过 `OnXxx func` 回调（如 `OnCreateWebInvite`、`OnSetAssistance`）由 `cmd/opengv` 中的控制器绑定业务服务。
