package dy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

type LiveGift struct {
	ID       int64
	Name     string
	Price    int
	Icon     string `json:",omitempty"`
	Category string `json:",omitempty"`
}

// liveGiftCatalog collects the room's full unlocked gift catalog (up to 120+ gifts)
// across three live sources on live.douyin.com:
//  1. Official `/webcast/gift/list/` JSON API (full multi-tab room catalog with HD icons)
//  2. Live page React `__STORE__.giftStore` (zero-latency cached catalog)
//  3. Rendered `[data-e2e="gifts-container"]` DOM gift bar items (fallback)
// Every entry is strictly verified for positive integer ID/price, unlocked status,
// and non-empty name before deduplicating and sorting by price ascending.
const liveGiftCatalog = `
const gifts = [];
const seen = new Set();
const pickIcon = (g, el) => {
  const u = g?.image?.url_list?.[0] || g?.icon?.url_list?.[0] || g?.image?.avg_url ||
    g?.preview_image?.url_list?.[0] || el?.querySelector?.('img')?.src || '';
  return typeof u === 'string' && /^https?:\/\//.test(u) ? u : '';
};
const pushGift = (g, cat, el, fromBar) => {
  if (!g || typeof g !== 'object') return;
  const id = Number(g.id ?? g.gift_id ?? 0);
  const price = Number(g.diamond_count ?? g.price ?? 0);
  const name = typeof g.name === 'string' ? g.name.trim() : '';
  const locked = (g.lockStatus !== undefined && g.lockStatus !== 0) ||
    g.lock_info?.lock === true || g.is_gray === true;
  if (!Number.isSafeInteger(id) || id <= 0 || !Number.isSafeInteger(price) || price <= 0 ||
      !name || locked || g.namingAvatar || g.afterSendAction || seen.has(id)) return;
  // Accept standard, luxury/effect, combo, and fan-club unlocked gifts (skip non-sendable system placeholders).
  const t = Number(g.type ?? 1);
  if (t !== 1 && t !== 2 && t !== 4 && t !== 8 && t !== 10 && t !== 11 && t !== 13) return;
  seen.add(id);
  gifts.push({id, name, price, icon: pickIcon(g, el), category: cat || '', fromBar: !!fromBar});
};

// Source 1: Official full gift list API on live.douyin.com (returns all tabs: 礼物 / 粉丝团 / 互动 / 豪华)
try {
  const listUrl = new URL('/webcast/gift/list/', location.origin);
  listUrl.search = new URLSearchParams({
    aid: '6383', app_name: 'douyin_web', live_id: '1', device_platform: 'web',
    room_id: roomID, to_user_id: ownerID, fetch_giftlist_from: '2',
    language: navigator.language || 'zh-CN', cookie_enabled: String(navigator.cookieEnabled),
    browser_language: navigator.language || 'zh-CN', browser_platform: navigator.platform || 'Win32'
  });
  const resp = await fetch(listUrl.href, {credentials: 'include'});
  if (resp.ok) {
    const j = await resp.json();
    const d = j?.data || {};
    if (Array.isArray(d.pages)) {
      for (const pg of d.pages) {
        const cat = typeof pg?.page_name === 'string' ? pg.page_name.trim() : '';
        if (Array.isArray(pg?.gifts)) {
          for (const g of pg.gifts) {
            if (g?.is_displayed_on_panel === false) continue;
            pushGift(g, cat, null, false);
          }
        }
      }
    }
    if (Array.isArray(d.gifts)) {
      for (const g of d.gifts) {
        if (g?.is_displayed_on_panel === false) continue;
        pushGift(g, '', null, false);
      }
    }
  }
} catch (_) {}

// Source 2: Live page React store (window.__STORE__.giftStore)
try {
  const gs = window.__STORE__?.giftStore;
  const collectStoreList = (arr, cat) => {
    if (!Array.isArray(arr)) return;
    for (const item of arr) pushGift(item?.gift || item, cat, null, false);
  };
  if (gs) {
    if (Array.isArray(gs.pages)) {
      for (const pg of gs.pages) collectStoreList(pg?.gifts, pg?.page_name || '');
    }
    collectStoreList(gs.giftList, '');
    collectStoreList(gs.allGifts, '');
    collectStoreList(gs.barGiftList, '');
    if (gs.giftMap && typeof gs.giftMap === 'object') {
      const vals = gs.giftMap instanceof Map ? Array.from(gs.giftMap.values()) : Object.values(gs.giftMap);
      collectStoreList(vals, '');
    }
  }
} catch (_) {}

// Source 3: Rendered bottom gift bar DOM fallback (always keeps quick-bar gifts fresh)
for (const el of document.querySelectorAll('[data-e2e="gifts-container"] .gift_item_gift_bar, [data-e2e="gifts-container"] [class*="gift_item"]')) {
  const fk = Object.keys(el).find(key => key.startsWith('__reactFiber$'));
  let fiber = fk ? el[fk] : null;
  while (fiber && !fiber.memoizedProps?.gift) fiber = fiber.return;
  const props = fiber?.memoizedProps;
  const gift = props?.gift;
  if (!gift || props.isToAnchor === false) continue;
  pushGift(gift, '', el, true);
}

gifts.sort((a, b) => (a.price - b.price) || (a.id - b.id));
`

type liveGiftReply struct {
	Gifts []LiveGift
	Error string
	HTTP  int
	Body  string
}

type roomEval func(context.Context, string) (any, error)

func ReadLiveGifts(ctx context.Context, eval roomEval, room Live) ([]LiveGift, error) {
	result, err := evalLiveGifts(ctx, eval, room, LiveGift{}, `return JSON.stringify({gifts});`)
	if err != nil {
		return nil, err
	}
	if len(result.Gifts) == 0 {
		return nil, errors.New("抖音暂未提供可送礼物")
	}
	return result.Gifts, nil
}

// ErrLiveGiftUnconfirmed means the request may have reached Douyin without a receipt.
var ErrLiveGiftUnconfirmed = errors.New("未收到送礼确认，请核对礼物记录或钻石余额")

// SendLiveGift submits one gift with the price just confirmed by the viewer.
func SendLiveGift(ctx context.Context, eval roomEval, room Live, gift LiveGift) error {
	for _, id := range []string{room.RoomID, room.OwnerID} {
		if n, err := strconv.ParseUint(id, 10, 64); err != nil || n == 0 {
			return errors.New("主播或直播间信息不完整")
		}
	}
	if gift.ID <= 0 || gift.Price <= 0 || gift.Name == "" {
		return errors.New("请选择礼物")
	}
	result, err := evalLiveGifts(ctx, eval, room, gift, `
const current = gifts.find(g => g.id === confirmed.ID);
if (!current || current.price !== confirmed.Price || current.name !== confirmed.Name) {
  return JSON.stringify({error: '礼物或价格已变化，请刷新后重新选择'});
}
if (typeof window.bdms !== 'object') return JSON.stringify({error: '直播间还没准备好，请稍后再试'});
const url = new URL('/webcast/gift/send/', location.origin);
const source = window.__INVISIBLE_QUERY__ ?? {};
url.search = new URLSearchParams({aid: '6383', app_name: 'douyin_web', live_id: '1', device_platform: 'web',
  language: navigator.language, enter_from: source.enter_from_merge ?? '', cookie_enabled: navigator.cookieEnabled,
  screen_width: screen.width, screen_height: screen.height, browser_language: navigator.language,
  browser_platform: navigator.platform});
const body = new URLSearchParams({room_id: roomID, to_room_id: roomID, to_user_id: ownerID,
  room_anchor_id: ownerID, to_user_ids: '', send_type: '4', send_scene: '1', gift_source: '0', buff_level: '0',
  gift_id: String(current.id), price: String(current.price), count: '1', extra: JSON.stringify({total_count: 1}),
  tags_extra: JSON.stringify({gift_source: current.fromBar ? 'gift_bar' : 'gift_panel', enter_from_merge: source.enter_from_merge ?? '', enter_method: source.enter_method ?? '', is_client: false})});
return await new Promise(resolve => {
  const req = new XMLHttpRequest();
  req.open('POST', url.href);
  req.withCredentials = true;
  req.timeout = 8000;
  req.setRequestHeader('Content-Type', 'application/x-www-form-urlencoded');
  req.setRequestHeader('rpc-persist-webcast-trace-id', crypto.randomUUID());
  req.onload = () => resolve(JSON.stringify({http: req.status, body: req.responseText}));
  req.onerror = req.ontimeout = req.onabort = () => resolve('{}');
  req.send(body.toString());
});`)
	if err != nil {
		return err
	}
	var reply struct {
		Code *int `json:"status_code"`
	}
	if result.HTTP != 200 || json.Unmarshal([]byte(result.Body), &reply) != nil || reply.Code == nil {
		return ErrLiveGiftUnconfirmed
	}
	switch *reply.Code {
	case 0:
		return nil
	case 40001:
		return errors.New("钻石余额不足")
	default:
		return fmt.Errorf("抖音未接受送礼（%d）", *reply.Code)
	}
}

func evalLiveGifts(ctx context.Context, eval roomEval, room Live, gift LiveGift, action string) (liveGiftReply, error) {
	args, _ := json.Marshal([]any{room.WebRID, room.RoomID, room.OwnerID, gift})
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	value, err := eval(ctx, "const [webRID, roomID, ownerID, confirmed] = "+string(args)+`;
if (location.origin !== 'https://live.douyin.com' || location.pathname !== '/' + webRID ||
    document.readyState !== 'complete') return JSON.stringify({error: '直播间还没准备好，请稍后再试'});
`+liveGiftCatalog+action)
	encoded, _ := value.(string)
	var result liveGiftReply
	if err != nil || json.Unmarshal([]byte(encoded), &result) != nil {
		if gift.ID != 0 {
			return result, ErrLiveGiftUnconfirmed
		}
		return result, errors.New("礼物列表暂时无法读取")
	}
	if result.Error != "" {
		return result, errors.New(result.Error)
	}
	return result, nil
}
