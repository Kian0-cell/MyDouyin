## v0.3.60

- **彻底解决播放视频偶尔卡顿、听音乐/声音一段一段断续及电脑跟着卡顿**：
  - **WASAPI 音频缓冲 6 倍扩容 + 最高线程优先级（根治声音一段一段）**：启动时正式启用 `audio.SetLatency(audio.LatencyPlayback)`（从默认 40ms 游戏交互缓冲升级为 **250ms 专业播放缓冲**，音画同步自动补偿零偏移），并将 Windows WASAPI 音频送帧线程提升至 `THREAD_PRIORITY_HIGHEST (+2)`，彻底杜绝 4K 解码、超分或后台任务抢占导致的音频断续；
  - **解除 GC 抖动死循环与切视频缺页风暴（根治 CPU 飙高与 200→600 MB 内存过山车）**：
    - 之前 `v0.3.58` 将 `GOMEMLIMIT` 压到 `110 MiB` 低于活跃堆大小，导致 Go 持续高频触发 GC 吃满 CPU 并卡死音频/视频与整机；现恢复为健康区间 `GOGC=80` + `MemoryLimit=240 MiB`，GC CPU 占用回落至 `< 1%`；
    - 停止在切视频 / 开关 OCR 时调用 `SetProcessWorkingSetSizeEx` 强制清空工作集，避免把正在用的音频/视频内存踢进页面文件引发硬缺页卡顿与工作集飙升（仅在隐藏到托盘或切换大模式时回收）；
  - **Media Foundation / D3D11 热路径零分配优化 + 显存/内存减负**：
    - `mf_windows.go` 的 `callRaw` 改用栈上 `[16]uintptr` 缓冲，消除 60fps 播放期间每秒数千次 COM 切片堆分配；
    - D3D11 视频共享纹理环从 4 帧收敛为标准 3 帧三缓冲，每个 4K 播放器直省 **33 MB** 显存/共享内存且保持流畅不掉帧。
