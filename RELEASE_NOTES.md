## v0.3.3

- 修复 Windows 内置 D3D11 超分在个别非标准分辨率/超宽屏 2K 视频（如手机录屏 2340×1080、2412×1080、2532×1170 等）上偶发斜向花屏/撕裂错位的问题：
  - 将 Media Foundation TransferVideoFrame 输入纹理与超分输出共享纹理全部强制按 16 像素宏块边界对齐（搭配精确源矩形裁剪与安全 UV 钳位），避免 DXVA 硬件解码与跨设备共享纹理行跨距（RowPitch）错位；
  - 对非 8 像素对齐的超宽屏/异形录屏自动绕过 NVIDIA 专有 VSR 驱动张量跨距异常路径，改走 D3D11 高质量硬件升频 + 四阶段多尺度 GPU 细节重建着色器，标准 720P/1080P/2K 仍保持 RTX VSR；
  - 每次 GPU 着色器绘制结束后调用 D3D11 ClearState 重置共享 ImmediateContext 管线状态，防止脏视口/着色器状态干扰 Media Foundation 解码。
