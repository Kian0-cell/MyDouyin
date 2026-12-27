## v0.3.50

- **彻底修复起播偶发黑屏停在「载入中…」并大幅优化解析加载与超分切换流畅度**：
  - **修复非 8 对齐软解切换竞态卡黑屏（`mf_windows.go` + `sw_decode_windows.go`）**：移除 `eventLoadedMetadata` 回调线程里的异步切软解调用，并改为在引擎热替换完成后持锁读取最新 `playing / rate / vol / muted` 状态并主动唤醒 `wake()`，彻底杜绝新引擎丢掉 `Play()` 永久停在黑屏「载入中…」；
  - **零浪费 `rangeStream` 已缓冲首部数据回收（`mf_stream_windows.go`）**：当 Media Foundation 跳转到尾部解析 `moov` 关连前，零网络 IO 将 `bufio.Reader` 中已下载的首部数据全部回收进 256 KiB 首部 RAM 缓存，回跳播放首 GOP 0ms 直出不重连；
  - **进程级 1 槽温热 RTX VSR 管线复用池（`mf_windows.go` + `vsr_windows.go`）**：上下刷同分辨率视频（如连续 1080P 抖音流）直接复用已分配好的 40MB+ 显存纹理与热启 RTX VSR Tensor Core 管线，配合原位热切档位，实现真正 0ms 切视频超分衔接；
  - **分轨 MP4 块吞吐提速 4×（`internal/media/mp4_split.go`）**：首包 64 KiB 立即发布保秒开，后续按 128 KiB 批量填充与刷写（锁与通道开销降为 1/4），2K/4K 60fps 与 2×/3× 快进更稳更顺；
  - **高帧率与原生 4K 超分智能自适应**：对 90/120fps 高帧 2K/4K 流自动走 10-Tap 极速精修锁帧，对原生 4K 片源自动精调锐化系数保持通透自然；
  - **修复浅色主题下右上角超分菜单白底白字看不清 + 视频浮层统一影院暗玻璃**：新增专用 `applyVideoLiquidGlassChrome` 深黑曜石液态玻璃材质，使超分快捷菜单（含旋转青光边框与液态玻璃透明度滑块）、倍速胶囊、加载与缓冲浮层在浅色和深色主题下都清晰锐利、与视频画面完美融合。
