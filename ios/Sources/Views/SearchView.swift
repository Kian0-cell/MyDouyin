import SwiftUI

struct SearchView: View {
    let client: CoreClient

    @State private var query = ""
    @State private var selectedMode = ""
    @State private var sections: [SearchSection] = []
    @State private var suggestions: [String] = []
    @State private var recentSearches: [String] = []
    @State private var hotSearches: [String] = []
    @State private var orbitCards: [MediaCard] = []
    @State private var orbitCursor = ""
    @State private var loadingOrbit = false
    @State private var orbitSourceIdx = 0
    @State private var searching = false
    @State private var activeCard: MediaCard?
    @State private var debounceTask: Task<Void, Never>?
    @State private var suggestTask: Task<Void, Never>?
    @State private var searchTask: Task<Void, Never>?
    @State private var loginTargetMode: String?
    @State private var searchVerifyRetryInFlight = false

    private let filterModes: [(id: String, label: String)] = [
        ("", "全部"),
        ("douyin", "抖音"),
        ("bili", "B站"),
        ("hongguo", "红果"),
        ("youtube", "YouTube"),
        ("tiktok", "TikTok"),
        ("tvbox", "影视")
    ]

    var body: some View {
        ZStack(alignment: .top) {
            Color.black.ignoresSafeArea()

            if query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && sections.isEmpty {
                // Idle Gravity Field (引力场) + recent/hot search chips
                VStack(spacing: 0) {
                    Spacer().frame(height: 112)
                    GravityFieldView(
                        cards: orbitCards,
                        isLoading: loadingOrbit,
                        onSelect: { card in activeCard = card },
                        onRefresh: { Task { await loadOrbitCards(advanceSource: true) } }
                    )
                    .frame(maxWidth: .infinity, maxHeight: .infinity)

                    if !recentSearches.isEmpty || !hotSearches.isEmpty {
                        recentAndHotBar
                            .padding(.bottom, 92)
                    } else {
                        Spacer().frame(height: 92)
                    }
                }
            } else {
                searchResultsScroll
            }

            // Top floating Liquid Glass search bar + platform filter strip
            VStack(spacing: 8) {
                HStack(spacing: 10) {
                    Image(systemName: "magnifyingglass")
                        .foregroundStyle(.white.opacity(0.75))
                    TextField("搜索视频、短剧、UP主、影视…", text: $query)
                        .foregroundStyle(.white)
                        .submitLabel(.search)
                        .onSubmit {
                            triggerImmediateSearch(forceRefresh: false)
                        }
                    if searching {
                        ProgressView()
                            .tint(.white)
                            .controlSize(.small)
                    }
                    if !query.isEmpty {
                        Button {
                            debounceTask?.cancel()
                            suggestTask?.cancel()
                            searchTask?.cancel()
                            query = ""
                            sections = []
                            suggestions = []
                        } label: {
                            Image(systemName: "xmark.circle.fill")
                                .foregroundStyle(.white.opacity(0.6))
                        }

                        Button("搜索") {
                            triggerImmediateSearch(forceRefresh: false)
                        }
                        .font(.caption.weight(.bold))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 5)
                        .background(Color.douyinAccent, in: Capsule())
                    }
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 11)
                .liquidGlassCapsule(interactive: true)
                .padding(.horizontal, 16)

                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(filterModes, id: \.id) { item in
                            let active = item.id == selectedMode
                            Button {
                                selectedMode = item.id
                                if !query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                                    Task { await runSearch(forceRefresh: false) }
                                }
                            } label: {
                                Text(item.label)
                                    .font(.caption.weight(active ? .bold : .medium))
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 12)
                                    .padding(.vertical, 6)
                                    .liquidGlassCapsule(interactive: true, tint: active ? .douyinAccent : nil)
                            }
                        }
                    }
                    .padding(.horizontal, 16)
                }

                // Live autocomplete suggestions dropdown
                if !suggestions.isEmpty {
                    VStack(alignment: .leading, spacing: 0) {
                        ForEach(suggestions.prefix(6), id: \.self) { sug in
                            Button {
                                query = sug
                                suggestions = []
                                Task { await runSearch(forceRefresh: false) }
                            } label: {
                                HStack(spacing: 8) {
                                    Image(systemName: "magnifyingglass")
                                        .font(.caption)
                                        .foregroundStyle(.white.opacity(0.55))
                                    Text(sug)
                                        .font(.subheadline)
                                        .foregroundStyle(.white)
                                    Spacer()
                                }
                                .padding(.horizontal, 14)
                                .padding(.vertical, 10)
                            }
                            .buttonStyle(.plain)
                        }
                    }
                    .liquidGlassCard(cornerRadius: 16)
                    .padding(.horizontal, 16)
                }
            }
            .padding(.top, 8)
        }
        .onAppear {
            if orbitCards.isEmpty {
                let cached = FeedCardPool.shared.sample(count: 10)
                if !cached.isEmpty {
                    orbitCards = cached
                }
            }
        }
        .task {
            if orbitCards.isEmpty {
                let cached = FeedCardPool.shared.sample(count: 10)
                if !cached.isEmpty {
                    orbitCards = cached
                }
            }
            async let sugJob: Void = loadInitialSuggest()
            await loadOrbitCards()
            await sugJob
        }
        .onChange(of: query) { _, newValue in
            debounceTask?.cancel()
            suggestTask?.cancel()
            let trimmed = newValue.trimmingCharacters(in: .whitespacesAndNewlines)
            if trimmed.isEmpty {
                sections = []
                suggestions = []
                return
            }
            suggestTask = Task {
                try? await Task.sleep(nanoseconds: 250_000_000)
                guard !Task.isCancelled else { return }
                let modeKey = selectedMode.isEmpty ? "douyin" : selectedMode
                if let resp = try? await client.suggest(query: trimmed, mode: modeKey) {
                    suggestions = resp.suggestions ?? []
                }
            }
            guard trimmed.count >= 2 else { return }
            debounceTask = Task {
                try? await Task.sleep(nanoseconds: 550_000_000)
                guard !Task.isCancelled else { return }
                await runSearch(forceRefresh: false)
            }
        }
        .fullScreenCover(item: $activeCard) { card in
            VideoPlayerView(client: client, card: card, isEmbedded: false, isActive: true)
        }
        .sheet(isPresented: Binding(
            get: { loginTargetMode != nil },
            set: { if !$0 { loginTargetMode = nil } }
        )) {
            let mode = loginTargetMode ?? "douyin"
            let trimmedQ = query.trimmingCharacters(in: .whitespacesAndNewlines)
            let encQ = trimmedQ.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) ?? trimmedQ
            let vPath = (mode == "douyin" && !trimmedQ.isEmpty)
                ? "/aweme/v1/web/general/search/single/?device_platform=webapp&aid=6383&channel=channel_pc_web&keyword=\(encQ)&offset=0&count=10&search_channel=aweme_general"
                : ""
            LoginSheetView(
                client: client,
                initialMode: mode,
                openMainSiteForVerify: mode == "douyin" && !trimmedQ.isEmpty,
                verifyPath: vPath
            ) {
                Task { await runSearch(forceRefresh: true) }
            }
        }
    }

    private var recentAndHotBar: some View {
        VStack(alignment: .leading, spacing: 8) {
            if !recentSearches.isEmpty {
                HStack {
                    Text("最近搜索")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(.white.opacity(0.6))
                    Spacer()
                    Button("清空") {
                        Task {
                            await client.forgetSearch()
                            recentSearches = []
                        }
                    }
                    .font(.caption2)
                    .foregroundStyle(.white.opacity(0.6))
                }
                .padding(.horizontal, 16)

                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(recentSearches.prefix(10), id: \.self) { word in
                            Button {
                                query = word
                                suggestions = []
                                Task { await runSearch(forceRefresh: false) }
                            } label: {
                                Text(word)
                                    .font(.caption)
                                    .foregroundStyle(.white.opacity(0.9))
                                    .padding(.horizontal, 12)
                                    .padding(.vertical, 6)
                                    .liquidGlassCapsule()
                            }
                        }
                    }
                    .padding(.horizontal, 16)
                }
            }
        }
    }

    private var searchResultsScroll: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                if searching && sections.isEmpty {
                    HStack {
                        Spacer()
                        ProgressView("搜索全平台…").tint(.white).foregroundStyle(.white.opacity(0.8))
                        Spacer()
                    }
                    .padding(.top, 90)
                } else {
                    ForEach(sections) { sec in
                        if let items = sec.items, !items.isEmpty {
                            VStack(alignment: .leading, spacing: 10) {
                                Text(sec.label)
                                    .font(.headline.weight(.bold))
                                    .foregroundStyle(.white)
                                    .padding(.horizontal, 16)
                                ScrollView(.horizontal, showsIndicators: false) {
                                    HStack(spacing: 12) {
                                        ForEach(items) { item in
                                            Button {
                                                activeCard = item
                                            } label: {
                                                MediaCardTile(card: item)
                                                    .frame(width: 150)
                                            }
                                            .buttonStyle(.plain)
                                        }
                                    }
                                    .padding(.horizontal, 16)
                                }
                            }
                        } else if let err = sec.error, !err.isEmpty {
                            HStack(spacing: 10) {
                                VStack(alignment: .leading, spacing: 3) {
                                    Text(sec.label)
                                        .font(.subheadline.weight(.bold))
                                        .foregroundStyle(.white)
                                    Text(err)
                                        .font(.caption)
                                        .foregroundStyle(.white.opacity(0.72))
                                        .lineLimit(2)
                                }
                                Spacer()
                                Button("去登录/验证") {
                                    loginTargetMode = sec.source
                                }
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(.white)
                                .padding(.horizontal, 12)
                                .padding(.vertical, 7)
                                .liquidGlassCapsule(tint: .douyinAccent)
                            }
                            .padding(14)
                            .liquidGlassCard(cornerRadius: 16)
                            .padding(.horizontal, 16)
                        }
                    }
                }
            }
            .padding(.top, 114)
            .padding(.bottom, 105)
        }
    }

    private func loadInitialSuggest() async {
        if let resp = try? await client.suggest(query: "", mode: "douyin") {
            recentSearches = resp.recent ?? []
            hotSearches = resp.hot ?? []
        }
    }

    private func loadOrbitCards(advanceSource: Bool = false) async {
        if loadingOrbit { return }
        loadingOrbit = true
        defer { loadingOrbit = false }

        if advanceSource {
            orbitSourceIdx = (orbitSourceIdx + 1) % 3
        }
        // Fetch Douyin, Bilibili, and Hongguo concurrently and interleave them
        // so Gravity Field always showcases a vibrant multi-platform universe.
        async let dyPage = try? client.feed(mode: "douyin", channel: "recommend", cursor: orbitCursor)
        async let biliPage = try? client.feed(mode: "bili", channel: "", cursor: "")
        async let hgPage = try? client.feed(mode: "hongguo", channel: "", cursor: "")

        let dyRes = await dyPage
        let biliRes = await biliPage
        let hgRes = await hgPage

        if let next = dyRes?.nextCursor, !next.isEmpty {
            orbitCursor = next
        }

        let buckets: [[MediaCard]] = [
            (dyRes?.allCards ?? []).shuffled(),
            (biliRes?.allCards ?? []).shuffled(),
            (hgRes?.allCards ?? []).shuffled()
        ]
        var mixed: [MediaCard] = []
        var seen = Set<String>()
        var idx = [0, 0, 0]
        while mixed.count < 10 {
            var added = false
            for offset in 0..<3 {
                let b = (orbitSourceIdx + offset) % 3
                let list = buckets[b]
                while idx[b] < list.count {
                    let cand = list[idx[b]]
                    idx[b] += 1
                    if seen.insert(cand.uniqueKey).inserted {
                        mixed.append(cand)
                        added = true
                        break
                    }
                }
                if mixed.count >= 10 { break }
            }
            if !added { break }
        }
        if !mixed.isEmpty {
            orbitCards = mixed
            return
        }
        // Final fallback: sample from shared FeedCardPool so Gravity Field is never empty
        let fallback = FeedCardPool.shared.sample(count: 10)
        if !fallback.isEmpty {
            orbitCards = fallback
        }
    }

    private func triggerImmediateSearch(forceRefresh: Bool) {
        debounceTask?.cancel()
        suggestTask?.cancel()
        searchTask?.cancel()
        suggestions = []
        UIApplication.shared.sendAction(#selector(UIResponder.resignFirstResponder), to: nil, from: nil, for: nil)
        searchTask = Task {
            await runSearch(forceRefresh: forceRefresh)
        }
    }

    private func runSearch(forceRefresh: Bool) async {
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        searching = true
        suggestions = []
        defer { searching = false }
        sections = (try? await client.search(keyword: trimmed, mode: selectedMode, forceRefresh: forceRefresh)) ?? []
        if let dySec = sections.first(where: { $0.source == "douyin" }),
           let err = dySec.error, err.contains("验证"),
           (dySec.items ?? []).isEmpty {
            if !searchVerifyRetryInFlight {
                searchVerifyRetryInFlight = true
                loginTargetMode = "douyin"
            } else {
                searchVerifyRetryInFlight = false
            }
        } else {
            searchVerifyRetryInFlight = false
        }
        await loadInitialSuggest()
    }
}
