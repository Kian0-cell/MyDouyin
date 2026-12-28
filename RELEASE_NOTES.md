## v0.3.59

- **紧急热修 `v0.3.58` 视频起播/切视频瞬间 OCR 空指针闪退**：
  - 修复 `internal/app/ocr_sub.go` 中当解码器首帧尚未就绪（`uivideo.SnapshotBand` 返回 `nil`）时，Go 带类型空指针赋给 `image.Image` 接口导致 `videoImg.Bounds()` 触发 `nil pointer dereference` 闪退的问题；
  - 为 OCR 后台采帧协程补充 `recover()` 异常兜底日志，确保任何瞬时截屏/识别异常都不会影响主程序播放；
  - 完整保留 `v0.3.58` 全部内存瘦身（~100 MB 工作集控制、零常驻 D3D11 截屏缓冲）、硬字幕开关修复与 OCR 2.2 精准度优化。
