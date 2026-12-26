## v0.3.40

- **全域 Apple 级弹簧物理动效系统全面升级（`motion_presets.go`）**：
  - **统一 GPU 合成弹簧物理引擎**：新增 8 套 Apple macOS / visionOS 风格阻尼弹簧预设（`springModal`、`springPopover`、`springOSD`、`springPill`、`springCard`、`springKnob`、`springTactile`、`springCurve`），全部在 GPU 绘制管线执行且自动遵循系统减弱动态效果偏好；
  - **10 段 EQ 频响曲线弹簧丝滑形变**：点击切换 15 套大师 EQ 预设或一键归零时，频响曲线与 10 个发光控制点不再跳变，而是以物理弹簧实时平滑形变过渡；
  - **液态玻璃滑块阻尼回弹升级**：音量、弹幕与 10 段 EQ 液态玻璃放大镜滑块接入 `springKnob` 弹性放大/回弹物理曲线，手感更跟手；
  - **全域弹窗、浮层、OSD 与卡片触感统一升级**：
    - 设置、EQ 调音台、观看历史、全局搜索弹窗全面接入弹簧缩放上浮入场（`modalTransition`）；
    - 控制栏弹出菜单（音量/倍速/清晰度/字幕）、睡眠定时、引力场热搜榜接入弹性弹出（`popoverTransition`）；
    - 居中液态玻璃 OSD 接入顶部弹簧下落入场与平滑进度条动画（`osdTransition`）；
    - 续播胶囊、A-B 循环胶囊、剪贴板链接雷达、引力场轨道卡片与观看历史卡片全面接入悬停浮起与按压微压缩触感弹簧，引力场 3D 鼠标视差同步升级为弹簧阻尼跟随。
