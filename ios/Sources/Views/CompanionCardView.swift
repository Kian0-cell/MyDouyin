import SwiftUI

/// Desktop Companion LAN pairing & 1-click multi-platform account sync card.
struct CompanionCardView: View {
    let client: CoreClient
    var onSynced: () -> Void

    @State private var status: CompanionStatus?
    @State private var peers: [CompanionPeer] = []
    @State private var isScanning = false
    @State private var isWorking = false
    @State private var customURL = ""
    @State private var pairCode = ""
    @State private var notice: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Label("电脑端伴侣互联 (Companion)", systemImage: "laptopcomputer.and.iphone")
                    .font(.subheadline.weight(.bold))
                    .foregroundStyle(.white)
                Spacer()
                if status?.paired == true {
                    Text(status?.online == true ? "● 已在线配对" : "● 已配对(离线)")
                        .font(.caption2.weight(.bold))
                        .foregroundStyle(status?.online == true ? .green : .orange)
                }
            }

            Text("在电脑端 MyDouyin 设置里开启「客厅伴侣服务」，即可在局域网自动发现并一键同步所有平台账号 Cookie 与配置。")
                .font(.caption)
                .foregroundStyle(.white.opacity(0.66))

            if let notice {
                Text(notice)
                    .font(.caption)
                    .foregroundStyle(.white.opacity(0.9))
                    .padding(.horizontal, 10)
                    .padding(.vertical, 6)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
            }

            if status?.paired == true {
                VStack(alignment: .leading, spacing: 6) {
                    if let name = status?.name, !name.isEmpty {
                        Text("已连接：\(name)")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.white)
                    }
                    if let url = status?.url, !url.isEmpty {
                        Text(url)
                            .font(.caption2.monospaced())
                            .foregroundStyle(.white.opacity(0.55))
                    }
                }
                HStack(spacing: 10) {
                    Button {
                        Task { await syncNow() }
                    } label: {
                        Label(isWorking ? "同步中…" : "一键同步全部账号", systemImage: "arrow.triangle.2.circlepath")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.white)
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 9)
                            .liquidGlassCapsule(tint: .douyinAccent)
                    }
                    .disabled(isWorking)

                    Button(role: .destructive) {
                        Task { await unpair() }
                    } label: {
                        Text("断开")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.red)
                            .padding(.horizontal, 16)
                            .padding(.vertical, 9)
                            .liquidGlassCapsule()
                    }
                    .disabled(isWorking)
                }
            } else {
                HStack(spacing: 8) {
                    Button {
                        Task { await discover() }
                    } label: {
                        Label(isScanning ? "扫描局域网…" : "自动发现电脑", systemImage: "dot.radiowaves.left.and.right")
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 8)
                            .liquidGlassCapsule()
                    }
                    .disabled(isScanning)
                    Spacer()
                }

                if !peers.isEmpty {
                    VStack(spacing: 6) {
                        ForEach(peers) { peer in
                            Button {
                                customURL = peer.url
                                notice = "已选中 \(peer.name)，请输入电脑上显示的配对码"
                            } label: {
                                HStack {
                                    Image(systemName: "desktopcomputer")
                                        .foregroundStyle(Color.douyinAccent)
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(peer.name)
                                            .font(.caption.weight(.semibold))
                                            .foregroundStyle(.white)
                                        Text(peer.url)
                                            .font(.caption2.monospaced())
                                            .foregroundStyle(.white.opacity(0.55))
                                    }
                                    Spacer()
                                    Text("选择")
                                        .font(.caption2.weight(.semibold))
                                        .foregroundStyle(Color.douyinAccent)
                                }
                                .padding(10)
                                .background(Color.white.opacity(0.06), in: RoundedRectangle(cornerRadius: 12))
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }

                VStack(spacing: 8) {
                    TextField("电脑伴侣地址（如 http://192.168.1.10:21580）", text: $customURL)
                        .font(.caption.monospaced())
                        .foregroundStyle(.white)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .padding(10)
                        .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))

                    HStack(spacing: 8) {
                        TextField("6 位配对码", text: $pairCode)
                            .font(.caption.monospaced())
                            .foregroundStyle(.white)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .padding(10)
                            .background(Color.white.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))

                        Button {
                            Task { await pairNow() }
                        } label: {
                            Text(isWorking ? "配对中…" : "配对")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 18)
                                .padding(.vertical, 10)
                                .liquidGlassCapsule(tint: .douyinAccent)
                        }
                        .disabled(customURL.trimmingCharacters(in: .whitespaces).isEmpty || pairCode.trimmingCharacters(in: .whitespaces).isEmpty || isWorking)
                    }
                }
            }
        }
        .padding(16)
        .liquidGlassCard(cornerRadius: 22)
        .task {
            status = try? await client.companionStatus()
        }
    }

    private func discover() async {
        isScanning = true
        defer { isScanning = false }
        do {
            peers = try await client.companionDiscover()
            notice = peers.isEmpty ? "未在当前 Wi-Fi 发现电脑端，请确认已开启伴侣服务或手动输入地址" : "已发现 \(peers.count) 台电脑端设备"
        } catch {
            notice = "扫描失败：\(error.localizedDescription)"
        }
    }

    private func pairNow() async {
        isWorking = true
        defer { isWorking = false }
        do {
            status = try await client.companionPair(
                url: customURL.trimmingCharacters(in: .whitespacesAndNewlines),
                code: pairCode.trimmingCharacters(in: .whitespacesAndNewlines)
            )
            pairCode = ""
            notice = "配对成功！正在同步电脑端账号…"
            await syncNow()
        } catch {
            notice = "配对失败：\(error.localizedDescription)"
        }
    }

    private func syncNow() async {
        isWorking = true
        defer { isWorking = false }
        do {
            let res = try await client.companionSync()
            status = try? await client.companionStatus()
            let list = res.synced?.joined(separator: "、") ?? "全部配置"
            notice = res.message ?? "同步完成：\(list)"
            onSynced()
        } catch {
            notice = "同步失败：\(error.localizedDescription)"
        }
    }

    private func unpair() async {
        isWorking = true
        defer { isWorking = false }
        do {
            try await client.companionUnpair()
            status = try? await client.companionStatus()
            notice = "已断开电脑端配对"
        } catch {
            notice = "断开失败：\(error.localizedDescription)"
        }
    }
}
