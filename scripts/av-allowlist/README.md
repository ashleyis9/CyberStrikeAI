# cs2k-runner 杀软误报 —— 自管理白名单(只走正当路径)

红队测试机上, `cs2k-runner` 以及它调用的渗透工具(nmap、sqlmap、各类 PoC)经常被
杀毒软件/EDR **误报**, 可能"还没开测就被直接杀掉"。本目录提供**唯一正当**的解决方式:
由机器所有者, 对**自己机器**的 AV, 把 runner 显式加入信任/排除清单。

## 为什么走白名单, 而不是"免杀"

我们**明确不做、也不会实现**任何杀软对抗手段:
免杀 / 反检测 / 加壳 / 混淆 / 进程隐藏 / 篡改或禁用安全软件。原因:

1. **越界**: 那是恶意软件规避检测的技术, 不该出现在一个给红队自用、强调可审计的工具里。
2. **污染测试数据**: 隐藏/对抗手段会让你分不清目标机上的现象是"真实攻防结果"还是
   "runner 自己在跟 AV 较劲", 反而破坏测试的可信度。
3. **治本靠授权**: 你拥有这台测试机, 正确做法是"所有者给自己的 AV 显式放行",
   而不是"让程序偷偷躲过 AV"。白名单透明、可审计、可一键撤销。

所以 cs2k-runner 的二进制保持**干净、不混淆、可审计**(标准 Go 编译, 无加壳),
配合你自管理的 AV 排除即可。

## Windows Defender(最常见)

以**管理员**打开 PowerShell:

```powershell
# 添加排除(runner 进程 + 其目录, 可选再带工具目录)
./windows-defender-allow.ps1 -RunnerPath C:\cs2k\cs2k-runner.exe -ToolDir C:\Tools

# 撤销
./windows-defender-remove.ps1 -RunnerPath C:\cs2k\cs2k-runner.exe -ToolDir C:\Tools
```

脚本只调用官方 `Add-MpPreference`/`Remove-MpPreference`, 把 runner 的**进程名**与
**所在目录**加入排除, 全程打印它改了什么。第三方 AV 请在其"信任区/排除项"界面做同样的事
(加 runner 可执行文件路径 + 工具目录)。

## Linux

桌面级 Linux 一般没有常驻实时 AV; 若装了 ClamAV/商业 EDR, 在其配置里把 runner 的
安装路径(如 `/usr/local/bin/cs2k-runner`)与工具目录加入扫描排除即可。无通用一键脚本,
按你所用产品的文档操作。

## (可选)代码签名

误报率高时, 给 runner 做代码签名能进一步降低概率:

- **Windows**: 用你自己的证书 `signtool sign /fd SHA256 /a cs2k-runner.exe`;
  企业内网也可把自签证书加进本机"受信任的发布者"。
- **macOS**: `codesign --sign "Developer ID Application: <你>" cs2k-runner`,
  需要分发时再做公证(notarize)。

签名是"证明这是你自己构建的、未被篡改的二进制", 和白名单一样属于**正当、透明**的手段,
与免杀无关。
