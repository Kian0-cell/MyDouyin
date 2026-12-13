## v0.3.1

- 全面开放内置 D3D11 硬件超分覆盖 1K 以下、1080P 以及 2K（1440P）全分辨率升频至 4K：
  - 默认开启 2K→4K 硬件超分：480P / 720P / 1080P（2×）与 2K 1440P（1.5×）片源均通过 D3D11 VideoProcessor（RTX VSR / Intel VSR / 通用高质量）升频至 4K（3840×2160 / 2160×3840），再叠加 GPU FidelityFX CAS 自适应锐化与细节恢复；原生 4K 片源直出 1× CAS 锐化；
  - 播放器右上角实时超分徽章升级为直接显示输入→输出分辨率（如 RTX超分 2K→4K · CAS / RTX超分 1080P→4K · CAS / D3D11超分 720P→2K · CAS），一眼确认超分正在生效；
  - 在超分徽章弹出菜单与「设置 → 播放 → 内置显卡超分」均新增「2K 片源升频至 4K」一键开关（默认开启），低配核显设备也可按需切回仅 1080P 以下升频。
- 修复 Companion Docker 多架构镜像构建与推送工作流：补齐 Dockerfile 在 go mod download 前复制本地 third_party/mygo/go.mod，并将镜像目标改为当前仓库对应的 GHCR 命名空间。
