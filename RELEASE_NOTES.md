## v0.3.41

- **次世代视觉、着色器背景、霓虹图表与 Bento 仪表盘全面升级**（融合 `shaders.paper.design` / `hover.dev` / `orbui.dev` / `evilcharts.com` / `boardui.com` / `bencho.dev` / `originkit.dev` / `transitions.dev` 设计语言）：
  - **动态流体极光网格背景（`attachAuroraMesh`）**：引力场底层升级为原生 GPU 实时三光源流体极光网格，沿利萨如曲线柔和呼吸流动并随鼠标位置微偏转，深浅主题自适应且超低功耗（24fps 丝滑呼吸）；
  - **磁吸流光聚光灯悬停交互（`attachSpotlightSheen`）**：引力场轨道卡片、观看历史卡片、Bento 仪表盘磁贴全面接入跟随鼠标实时移动的径向高光聚光灯，移入即亮、移出柔隐；
  - **呼吸流光智能状态光球（`drawStatusOrb`）**：在引力场灵动问候胶囊、10 段 EQ 实时调音台状态栏与今日观影 Bento 卡片中嵌入多环呼吸发光状态球；
  - **BoardUI Bento 观影仪表盘 + EvilCharts 霓虹图表**：
    - 观看历史顶部升级为 5 格 Bento 液态玻璃仪表盘（今日观看 + 呼吸光球 / 待续播 / 完播率 + 发光环形进度圆弧 / 累计时长 / **EvilCharts 风格近 7 天霓虹折线渐变面积图**）；
    - 10 段 EQ 频响图升级发光垂直增益光柱与霓虹节点。
