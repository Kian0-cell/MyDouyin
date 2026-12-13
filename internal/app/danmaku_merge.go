package app

import (
	"strings"
	"unicode"
)

// dmMergeMode controls how aggressively duplicate danmaku are folded together.
type dmMergeMode uint8

const (
	// dmMergeSmart (default): semantic normalization (fullwidth, trad/simp,
	// repeated chars/emojis, trailing filler particles) + fuzzy similarity for
	// >=4-char follow-along spam, protecting short bullets from false merges.
	dmMergeSmart dmMergeMode = iota
	// dmMergeStandard: exact + fullwidth/case/trad-simp + repeated char/emoji
	// collapse only (zero fuzzy matching).
	dmMergeStandard
	// dmMergeStrong: smart + cross-mode (scroll/top/bottom) + extended sliding
	// merge window + stronger fuzzy clustering for high-density spam bursts.
	dmMergeStrong
)

func normalizeDMMergeMode(s string) dmMergeMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "standard":
		return dmMergeStandard
	case "strong":
		return dmMergeStrong
	default:
		return dmMergeSmart
	}
}

func (m dmMergeMode) String() string {
	switch m {
	case dmMergeStandard:
		return "standard"
	case dmMergeStrong:
		return "strong"
	default:
		return "smart"
	}
}

func (m dmMergeMode) label() string {
	switch m {
	case dmMergeStandard:
		return "标准"
	case dmMergeStrong:
		return "强力"
	default:
		return "智能"
	}
}

// dmTradToSimp maps common Traditional Chinese danmaku characters to Simplified
// so cross-region identical comments (e.g. 來了 / 来了, 厲害 / 厉害) fold cleanly.
var dmTradToSimp = map[rune]rune{
	'來': '来', '厲': '厉', '國': '国', '這': '这', '個': '个', '們': '们', '說': '说',
	'時': '时', '會': '会', '經': '经', '對': '对', '頭': '头', '聽': '听', '點': '点',
	'覺': '觉', '開': '开', '關': '关', '動': '动', '畫': '画', '愛': '爱', '樂': '乐',
	'無': '无', '為': '为', '發': '发', '過': '过', '還': '还', '進': '进', '現': '现',
	'實': '实', '樣': '样', '問': '问', '題': '题', '號': '号', '萬': '万', '與': '与',
	'從': '从', '給': '给', '讓': '让', '誰': '谁', '嗎': '吗', '麼': '么', '裡': '里',
	'後': '后', '氣': '气', '聲': '声', '淚': '泪', '夢': '梦', '戲': '戏', '劇': '剧',
	'場': '场', '報': '报', '難': '难', '離': '离', '譜': '谱', '尷': '尴', '驚': '惊',
	'險': '险', '殺': '杀', '瘋': '疯', '帥': '帅', '醜': '丑', '窮': '穷', '買': '买',
	'賣': '卖', '錢': '钱', '車': '车', '門': '门', '電': '电', '腦': '脑', '視': '视',
	'頻': '频', '網': '网', '紅': '红', '藍': '蓝', '綠': '绿', '黃': '黄', '書': '书',
	'語': '语', '詞': '词', '彈': '弹', '贊': '赞', '讚': '赞', '幣': '币', '轉': '转',
	'評': '评', '論': '论', '謝': '谢', '歡': '欢', '見': '见', '戰': '战', '勝': '胜',
	'敗': '败', '龍': '龙', '風': '风', '雲': '云', '飛': '飞', '魚': '鱼', '鳥': '鸟',
	'雞': '鸡', '豬': '猪', '貓': '猫', '寶': '宝', '貝': '贝', '親': '亲', '媽': '妈',
	'爺': '爷', '師': '师', '兒': '儿', '孫': '孙', '學': '学', '醫': '医', '藥': '药',
	'飯': '饭', '麵': '面', '歲': '岁', '鐘': '钟', '體': '体', '臉': '脸', '腳': '脚',
	'腸': '肠', '膽': '胆', '邊': '边', '遠': '远', '運': '运', '選': '选', '連': '连',
	'遲': '迟', '達': '达', '錯': '错', '錄': '录', '鐵': '铁', '銀': '银', '鑽': '钻',
	'長': '长', '張': '张', '強': '强', '當': '当', '總': '总', '結': '结', '級': '级',
	'線': '线', '組': '组', '終': '终', '絕': '绝', '繼': '继', '續': '续', '罰': '罚',
	'義': '义', '習': '习', '聯': '联', '興': '兴', '舉': '举', '舊': '旧', '藝': '艺',
	'節': '节', '華': '华', '葉': '叶', '處': '处', '虛': '虚', '補': '补', '裝': '装',
	'製': '制', '複': '复', '觀': '观', '規': '规', '計': '计', '記': '记', '討': '讨',
	'設': '设', '許': '许', '訴': '诉', '試': '试', '話': '话', '該': '该', '詳': '详',
	'誤': '误', '請': '请', '讀': '读', '變': '变', '貴': '贵', '費': '费', '貼': '贴',
	'賀': '賀', '資': '资', '賞': '赏', '質': '质', '賭': '赌', '賴': '赖', '賺': '赚',
	'賽': '赛', '贏': '赢', '趕': '赶', '跡': '迹', '躍': '跃', '軍': '军', '軟': '软',
	'較': '较', '載': '载', '輕': '轻', '輝': '辉', '輩': '辈', '輪': '轮', '輸': '输',
	'轟': '轰', '辦': '办', '辭': '辞', '農': '农', '適': '适', '遺': '遗', '鄰': '邻',
	'針': '针', '鎖': '锁', '鍋': '锅', '鍵': '键', '鎮': '镇', '鏡': '镜', '閃': '闪',
	'閉': '闭', '閒': '闲', '間': '间', '悶': '闷', '鬧': '闹', '聞': '闻', '閱': '阅',
	'隊': '队', '陽': '阳', '陰': '阴', '陣': '阵', '階': '阶', '際': '际', '陸': '陆',
	'隨': '随', '隱': '隐', '隻': '只', '雜': '杂', '靈': '灵', '靜': '静', '響': '响',
	'頁': '页', '頂': '顶', '項': '项', '順': '顺', '須': '须', '預': '预', '領': '领',
	'頗': '颇', '顆': '颗', '額': '额', '顏': '颜', '願': '愿', '類': '类', '顧': '顾',
	'顯': '显', '飄': '飘', '飲': '饮', '飾': '饰', '飽': '饱', '養': '养', '餓': '饿',
	'餘': '余', '館': '馆', '馬': '马', '駕': '驾', '罵': '骂', '驕': '骄', '驗': '验',
	'髮': '发', '鬥': '斗', '鬱': '郁', '鮮': '鲜', '鳳': '凤', '鳴': '鸣', '鴨': '鸭',
	'鵝': '鹅', '鷹': '鹰', '麗': '丽', '齊': '齐', '齡': '龄', '龜': '龟',
}

func init() {
	dmTradToSimp['賀'] = '贺'
}

// dmCollapseBracketEmojis collapses consecutive identical bracketed emoji codes
// such as "[赞][赞][赞]" -> "[赞]" while leaving distinct ones intact.
func dmCollapseBracketEmojis(text string) string {
	if !strings.ContainsRune(text, '[') {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	lastTag := ""
	i := 0
	for i < len(text) {
		if text[i] == '[' {
			if end := strings.IndexByte(text[i+1:], ']'); end > 0 && end <= 24 {
				tag := text[i : i+1+end+1]
				if tag != lastTag {
					out.WriteString(tag)
					lastTag = tag
				}
				i += len(tag)
				continue
			}
		}
		lastTag = ""
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}

func dmNormalizeRune(r rune) rune {
	// Fullwidth ASCII (!..~) -> halfwidth ASCII.
	if r >= 0xFF01 && r <= 0xFF5E {
		r -= 0xFEE0
	} else if r == 0x3000 {
		return ' '
	}
	if s, ok := dmTradToSimp[r]; ok {
		r = s
	}
	return unicode.ToLower(r)
}

// dmIsTrailingParticle reports filler Chinese modal particles commonly appended
// to follow-along danmaku ("太强了啊" vs "太强了", "笑死我了哈" vs "笑死我了").
func dmIsTrailingParticle(r rune) bool {
	switch r {
	case '啊', '呀', '哇', '呢', '吧', '了', '哦', '噢', '哈', '呐', '哪', '嘛', '哒', '咧', '嘞', '呗', '啦':
		return true
	}
	return false
}

// dmCollapsePeriodicChant reduces repeated 2-4 rune chants ("好听好听好听" -> "好听",
// "牛哇牛哇" -> "牛哇") to a single unit.
func dmCollapsePeriodicChant(rs []rune) []rune {
	n := len(rs)
	if n < 4 {
		return rs
	}
	for p := 2; p <= 4 && p*2 <= n; p++ {
		if n%p != 0 {
			continue
		}
		match := true
		for i := p; i < n; i++ {
			if rs[i] != rs[i%p] {
				match = false
				break
			}
		}
		if match {
			return rs[:p]
		}
	}
	return rs
}

// dmNormalizeKey builds a canonical duplicate-folding fingerprint for text at
// the given merge level.
func dmNormalizeKey(text string, level dmMergeMode) string {
	collapsed := dmCollapseBracketEmojis(text)
	var rs []rune
	var punct []rune
	for _, raw := range collapsed {
		r := dmNormalizeRune(raw)
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || unicode.Is(unicode.So, r) {
			rs = append(rs, r)
		} else if !unicode.IsSpace(r) {
			punct = append(punct, r)
		}
	}
	// Pure punctuation bullets ("？？？" / "？？？？？", "!!!" / "！！！！！"):
	// normalize fullwidth & collapse runs so repeated question/exclamation spam merges.
	if len(rs) == 0 {
		if len(punct) == 0 {
			return text
		}
		out := make([]rune, 0, len(punct))
		for _, r := range punct {
			switch r {
			case '？':
				r = '?'
			case '！':
				r = '!'
			case '。', '…':
				r = '.'
			}
			if len(out) == 0 || out[len(out)-1] != r {
				out = append(out, r)
			}
		}
		return string(out)
	}

	// Compress consecutive identical runs of >=3 runes down to 2:
	// "哈哈哈哈哈哈" -> "哈哈", "666666" -> "66", "233333" -> "233", "啊啊啊啊" -> "啊啊".
	comp := make([]rune, 0, len(rs))
	runChar := rune(0)
	runLen := 0
	for _, r := range rs {
		if r == runChar {
			runLen++
			if runLen <= 2 {
				comp = append(comp, r)
			}
		} else {
			runChar = r
			runLen = 1
			comp = append(comp, r)
		}
	}
	// Collapse periodic multi-char chants ("好听好听好听" -> "好听").
	comp = dmCollapsePeriodicChant(comp)

	// Smart & Strong levels strip trailing modal filler particles when enough
	// semantic core (>=3 runes) remains ("笑死我了啊" -> "笑死我", "太强了吧" -> "太强"),
	// and canonicalize ultra-common Chinese danmaku homophone slang pairs.
	if level != dmMergeStandard {
		for len(comp) >= 4 && dmIsTrailingParticle(comp[len(comp)-1]) {
			comp = comp[:len(comp)-1]
		}
		comp = dmCollapsePeriodicChant(comp)
		s := string(comp)
		s = dmSlangReplacer.Replace(s)
		return s
	}
	return string(comp)
}

var dmSlangReplacer = strings.NewReplacer(
	"我操", "卧槽",
	"我草", "卧槽",
	"卧草", "卧槽",
	"窝草", "卧槽",
	"牛批", "牛逼",
	"牛b", "牛逼",
	"离大谱", "离谱",
)

// dmNumeralSignature extracts the ordered sequence of digits and Chinese
// numerals from s. Two bullets with different numeral signatures (e.g.
// "老弹幕一" vs "老弹幕二", "第1集" vs "第2集", "弹幕10" vs "弹幕11") carry
// different factual meanings and must never be fuzzy-merged.
func dmNumeralSignature(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= '0' && r <= '9') || dmIsChineseNumeral(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func dmIsChineseNumeral(r rune) bool {
	switch r {
	case '零', '〇', '一', '二', '两', '三', '四', '五', '六', '七', '八', '九', '十', '百', '千', '万', '亿':
		return true
	}
	return false
}

// dmFuzzySimilar reports whether two normalized danmaku keys are near-identical
// follow-along variants (e.g. "前方高能" vs "前方高能预警", "前面高能预警").
// Short keys (<4 runes) and bullets with differing numbers/ordinals NEVER fuzzy-match.
func dmFuzzySimilar(a, b string, strong bool) bool {
	if a == b {
		return true
	}
	if dmNumeralSignature(a) != dmNumeralSignature(b) {
		return false
	}
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la < 4 || lb < 4 {
		return false
	}
	if la > lb {
		ra, rb = rb, ra
		la, lb = lb, la
	}
	maxLenDiff := 2
	if strong {
		maxLenDiff = 3
	}
	if lb-la > maxLenDiff {
		return false
	}
	// Prefix or clean containment match (e.g. "前方高能" inside "前方高能预警").
	if strings.Contains(string(rb), string(ra)) {
		return true
	}
	// Bounded Levenshtein edit distance (O(la * lb), tiny since danmaku <= ~30 runes).
	if lb > 32 {
		return false
	}
	// For Smart mode, require >=5 runes for pure substitution edits so unrelated
	// 4-char idioms differing by 1 char aren't falsely folded.
	if !strong && la < 5 {
		return false
	}
	maxDist := 1
	if la >= 6 {
		maxDist = 2
	}
	if strong {
		maxDist = 2
		if la >= 7 {
			maxDist = 3
		}
	}
	dist := dmLevenshtein(ra, rb, maxDist)
	if dist > maxDist {
		return false
	}
	sim := float64(lb-dist) / float64(lb)
	if strong {
		return sim >= 0.68
	}
	return sim >= 0.75
}

func dmLevenshtein(a, b []rune, limit int) int {
	la, lb := len(a), len(b)
	if lb-la > limit {
		return limit + 1
	}
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		rowMin := cur[0]
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			v := min(prev[j]+1, min(cur[j-1]+1, prev[j-1]+cost))
			cur[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > limit {
			return limit + 1
		}
		prev, cur = cur, prev
	}
	return prev[lb]
}
