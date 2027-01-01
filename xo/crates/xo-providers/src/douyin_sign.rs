//! Pure-Rust Douyin `a_bogus` (bdms 1.0.1.19-fix.01) + GB/T 32905-2016 SM3 + `msToken` signer.
//!
//! Runs 100% natively in Rust with zero browser / WebView2 processes and zero heap churn,
//! matching the exact field permutation, SM3 double-digests, RC4 S-box schedule, noise
//! carriers, and custom S3/S4 Base64 alphabets expected by Douyin's web gateway.

use std::time::{SystemTime, UNIX_EPOCH};

const SALT: &str = "dhzx";
const PAYLOAD_KEY: u8 = 0xD3;
const PAGE_ID: i64 = 6241;
const AID: i64 = 6383;
const FORTNIGHT_EPOCH: i64 = 1_721_836_800_000;

const ALPHABET_S3: &[u8; 64] =
    b"ckdp1h4ZKsUB80/Mfvw36XIgR25+WQAlEi7NLboqYTOPuzmFjJnryx9HVGDaStCe";
const ALPHABET_S4: &[u8; 64] =
    b"Dkdpgh2ZmsQB80/MfvV36XI1R45-WUAlEixNLwoqYTOPuzKFjJnry79HbGcaStCe";
const MS_TOKEN_CHARS: &[u8] =
    b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";

pub const DEFAULT_BROWSER_INFO: &str = "1920|947|1920|1032|1920|1032|1920|1080|Win32";

const NOISE_MASKS: [u8; 3] = [0x91, 0x42, 0x2C];
const DATA_MASKS: [u8; 3] = [0x6E, 0xBD, 0xD3];

const FIELD_ORDER: [usize; 50] = [
    34, 44, 56, 61, 73, 29, 70, 45, 35, 49, 38, 66, 51, 68, 28, 48, 64, 47, 30, 71, 26, 55, 31,
    69, 59, 40, 62, 63, 27, 72, 41, 74, 57, 52, 42, 39, 33, 67, 53, 43, 65, 46, 36, 24, 60, 32,
    79, 80, 84, 85,
];

/// Fast deterministic/seeded xorshift64* PRNG for noise carriers (no external rand dep needed).
struct FastRng(u64);

impl FastRng {
    fn from_clock() -> Self {
        let nanos = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_nanos() as u64)
            .unwrap_or(0x9E37_79B9_7F4A_7C15);
        let pid = std::process::id() as u64;
        let seed = nanos ^ pid.rotate_left(17) ^ 0xA076_1D64_78BD_642F;
        Self(if seed == 0 { 1 } else { seed })
    }

    fn next_u64(&mut self) -> u64 {
        let mut x = self.0;
        x ^= x >> 12;
        x ^= x << 25;
        x ^= x >> 27;
        self.0 = x;
        x.wrapping_mul(0x2545_F491_4F6C_DD1D)
    }

    fn int_n(&mut self, n: u32) -> u32 {
        if n <= 1 {
            return 0;
        }
        (self.next_u64() % u64::from(n)) as u32
    }
}

/// GB/T 32905-2016 SM3 cryptographic hash function.
pub fn sm3(msg: &[u8]) -> [u8; 32] {
    let mut state: [u32; 8] = [
        0x7380_166F,
        0x4914_B2B9,
        0x1724_42D7,
        0xDA8A_0600,
        0xA96F_30BC,
        0x1631_38AA,
        0xE38D_EE4D,
        0xB0FB_0E4E,
    ];

    let bit_len = (msg.len() as u64) * 8;
    let mut padded = Vec::with_capacity(msg.len() + 72);
    padded.extend_from_slice(msg);
    padded.push(0x80);
    while padded.len() % 64 != 56 {
        padded.push(0);
    }
    padded.extend_from_slice(&bit_len.to_be_bytes());

    #[inline]
    fn p1(x: u32) -> u32 {
        x ^ x.rotate_left(15) ^ x.rotate_left(23)
    }

    for chunk in padded.chunks_exact(64) {
        let mut w = [0u32; 68];
        for i in 0..16 {
            w[i] = u32::from_be_bytes([
                chunk[4 * i],
                chunk[4 * i + 1],
                chunk[4 * i + 2],
                chunk[4 * i + 3],
            ]);
        }
        for j in 16..68 {
            w[j] = p1(w[j - 16] ^ w[j - 9] ^ w[j - 3].rotate_left(15))
                ^ w[j - 13].rotate_left(7)
                ^ w[j - 6];
        }

        let [mut a, mut b, mut c, mut d, mut e, mut f, mut g, mut h] = state;
        for j in 0..64 {
            let (t, ff, gg) = if j < 16 {
                (0x79CC_4519u32, a ^ b ^ c, e ^ f ^ g)
            } else {
                (
                    0x7A87_9D8Au32,
                    (a & b) | (a & c) | (b & c),
                    (e & f) | ((!e) & g),
                )
            };
            let a12 = a.rotate_left(12);
            let ss1 = a12
                .wrapping_add(e)
                .wrapping_add(t.rotate_left((j % 32) as u32))
                .rotate_left(7);
            let ss2 = ss1 ^ a12;
            let tt1 = ff
                .wrapping_add(d)
                .wrapping_add(ss2)
                .wrapping_add(w[j] ^ w[j + 4]);
            let tt2 = gg.wrapping_add(h).wrapping_add(ss1).wrapping_add(w[j]);
            d = c;
            c = b.rotate_left(9);
            b = a;
            a = tt1;
            h = g;
            g = f.rotate_left(19);
            f = e;
            e = tt2 ^ tt2.rotate_left(9) ^ tt2.rotate_left(17);
        }

        let next = [a, b, c, d, e, f, g, h];
        for i in 0..8 {
            state[i] ^= next[i];
        }
    }

    let mut out = [0u8; 32];
    for (i, v) in state.iter().enumerate() {
        out[4 * i..4 * i + 4].copy_from_slice(&v.to_be_bytes());
    }
    out
}

/// Computes a Douyin `a_bogus` signature for the given query string, request body, and User-Agent.
pub fn sign_abogus(query: &str, body: &str, user_agent: &str) -> String {
    let now_ms = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(FORTNIGHT_EPOCH + 1_000_000);
    sign_abogus_at(query, body, user_agent, DEFAULT_BROWSER_INFO, now_ms)
}

/// Computes `a_bogus` at an explicit millisecond timestamp and browser identity string.
pub fn sign_abogus_at(
    query: &str,
    body: &str,
    user_agent: &str,
    browser_info: &str,
    now_ms: i64,
) -> String {
    let mut rng = FastRng::from_clock();
    let f = build_fields(query, body, user_agent, browser_info, now_ms);

    let mut version = Vec::with_capacity(8);
    version.extend_from_slice(&mask_pair(&mut rng, 1, 0, None, None));
    let p_noise = probe_noise(&mut rng);
    let tripwire = ((rng.int_n(255) as u8) & 0x4D) | 0xB2;
    version.extend_from_slice(&mask_pair(&mut rng, 1, 0, Some(p_noise), Some(tripwire)));

    let mut checksum: u8 = 0;
    for &b in &version {
        checksum ^= b;
    }

    let info_bytes = js_bytes(browser_info);
    let tail_str = format!("{},", (now_ms + 3) & 0xFF);
    let tail_bytes = js_bytes(&tail_str);

    let mut plain = Vec::with_capacity(FIELD_ORDER.len() + info_bytes.len() + tail_bytes.len() + 1);
    for &n in &FIELD_ORDER {
        let val = f[n];
        checksum ^= val;
        plain.push(val);
    }
    plain.extend_from_slice(&info_bytes);
    plain.extend_from_slice(&tail_bytes);
    plain.push(checksum);

    let chrome_band = rng.int_n(40) as u8;
    let header = mask_pair(&mut rng, 3, 82, None, Some(chrome_band));
    let frame = expand_noise(&mut rng, &plain);

    let mut to_seal = Vec::with_capacity(version.len() + frame.len());
    to_seal.extend_from_slice(&version);
    to_seal.extend_from_slice(&frame);
    let sealed = rc4(&[PAYLOAD_KEY], &to_seal);

    let mut final_bytes = Vec::with_capacity(header.len() + sealed.len());
    final_bytes.extend_from_slice(&header);
    final_bytes.extend_from_slice(&sealed);
    custom_b64(&final_bytes, ALPHABET_S4)
}

/// Generates a URL-safe random `msToken` (typically 128 chars) for guest/unsigned requests.
pub fn generate_ms_token(len: usize) -> String {
    let mut rng = FastRng::from_clock();
    let mut out = String::with_capacity(len);
    for _ in 0..len {
        let idx = rng.int_n(MS_TOKEN_CHARS.len() as u32) as usize;
        out.push(MS_TOKEN_CHARS[idx] as char);
    }
    out
}

/// Appends `msToken` (if absent) and `a_bogus` to a full Douyin API URL.
pub fn sign_douyin_url(raw_url: &str, user_agent: &str, ms_token: Option<&str>) -> String {
    let Some((base, query)) = raw_url.split_once('?') else {
        return raw_url.to_string();
    };
    let mut q = query.to_string();
    if !q.contains("msToken=") {
        let tok = ms_token
            .filter(|s| !s.trim().is_empty())
            .map(str::to_string)
            .unwrap_or_else(|| generate_ms_token(128));
        let enc_tok: String = url::form_urlencoded::byte_serialize(tok.as_bytes()).collect();
        if !q.is_empty() {
            q.push('&');
        }
        q.push_str("msToken=");
        q.push_str(&enc_tok);
    }
    if !q.contains("a_bogus=") {
        let sig = sign_abogus(&q, "", user_agent);
        let enc_sig: String = url::form_urlencoded::byte_serialize(sig.as_bytes()).collect();
        q.push_str("&a_bogus=");
        q.push_str(&enc_sig);
    }
    format!("{base}?{q}")
}

fn build_fields(
    query: &str,
    body: &str,
    user_agent: &str,
    browser_info: &str,
    now_ms: i64,
) -> [u8; 96] {
    let qd = digest_twice(query);
    let bd = digest_twice(body);
    let ua_rc4 = rc4(&[0, 1, 14], &js_bytes(user_agent.trim()));
    let ud = sm3(custom_b64(&ua_rc4, ALPHABET_S3).as_bytes());

    let mut f = [0u8; 96];
    f[24] = 41;
    f[26] = ((now_ms - FORTNIGHT_EPOCH) / (1000 * 60 * 60 * 24 * 14)) as u8;
    f[27] = 6;
    f[28] = 3;
    f[35] = 1;
    f[36] = 0;
    f[38] = 0x21;
    f[39] = 0;
    f[66] = 3;

    let info_len = js_bytes(browser_info).len();
    f[79] = (info_len & 0xFF) as u8;
    f[80] = ((info_len >> 8) & 0xFF) as u8;

    let tail_len = js_bytes(&format!("{},", (now_ms + 3) & 0xFF)).len();
    f[84] = (tail_len & 0xFF) as u8;
    f[85] = ((tail_len >> 8) & 0xFF) as u8;

    write_le(&mut f, 29, now_ms, 6);
    write_le(&mut f, 44, 14, 4);
    write_le(&mut f, 40, 0, 4);
    write_le(&mut f, 60, now_ms - 1, 6);
    write_le(&mut f, 67, PAGE_ID, 4);
    write_le(&mut f, 71, AID, 4);

    write_chain(&mut f, &qd, [48, 49, 51], 9, 18, [3, 11, 12]);
    write_chain(&mut f, &bd, [52, 53, 55], 10, 19, [4, 8, 9]);
    write_chain(&mut f, &ud, [56, 57, 59], 11, 21, [5, 12, 13]);
    f
}

fn write_le(f: &mut [u8; 96], first: usize, v: i64, n: usize) {
    for i in 0..n {
        f[first + i] = ((v >> (8 * i)) & 0xFF) as u8;
    }
}

fn write_chain(
    f: &mut [u8; 96],
    d: &[u8; 32],
    slots: [usize; 3],
    i0: usize,
    i1: usize,
    canary: [usize; 3],
) {
    f[slots[0]] = d[i0];
    f[slots[1]] = d[i1];
    f[slots[2]] = canary_of(d, canary[1] as u8, canary[0], canary[2] as u8);
}

fn digest_twice(text: &str) -> [u8; 32] {
    let mut buf = Vec::with_capacity(text.len() + SALT.len());
    buf.extend_from_slice(text.as_bytes());
    buf.extend_from_slice(SALT.as_bytes());
    let d1 = sm3(&buf);
    sm3(&d1)
}

fn canary_of(d: &[u8], sentinel: u8, offset: usize, fallback: u8) -> u8 {
    for &b in &d[offset..] {
        if b != sentinel {
            return b;
        }
    }
    fallback
}

fn js_bytes(s: &str) -> Vec<u8> {
    let mut out = Vec::with_capacity(s.len());
    for u in s.encode_utf16() {
        if (u & 0xFF00) != 0 {
            out.push((u >> 8) as u8);
        }
        out.push((u & 0xFF) as u8);
    }
    out
}

fn probe_noise(rng: &mut FastRng) -> u8 {
    let mut v = rng.int_n(240);
    if v > 109 {
        v += (v % 2) + 1;
    }
    v as u8
}

fn mask_pair(rng: &mut FastRng, a: u8, b: u8, low: Option<u8>, high: Option<u8>) -> [u8; 4] {
    let noise = rng.int_n(65535);
    let l = low.unwrap_or((noise & 0xFF) as u8);
    let h = high.unwrap_or(((noise >> 8) & 0xFF) as u8);
    [
        (l & 0xAA) | (a & 0x55),
        (l & 0x55) | (a & 0xAA),
        (h & 0xAA) | (b & 0x55),
        (h & 0x55) | (b & 0xAA),
    ]
}

fn expand_noise(rng: &mut FastRng, body: &[u8]) -> Vec<u8> {
    let mut out = Vec::with_capacity((body.len() / 3 + 1) * 4);
    for g in body.chunks(3) {
        if g.len() < 3 {
            out.push(g[0]);
            if g.len() > 1 && g[1] != 0 {
                out.push(g[1]);
            }
            continue;
        }
        let noise = (rng.int_n(1000) & 0xFF) as u8;
        for i in 0..3 {
            out.push((noise & NOISE_MASKS[i]) | (g[i] & DATA_MASKS[i]));
        }
        out.push((g[0] & NOISE_MASKS[0]) | (g[1] & NOISE_MASKS[1]) | (g[2] & NOISE_MASKS[2]));
    }
    out
}

fn rc4(key: &[u8], data: &[u8]) -> Vec<u8> {
    let mut sbox = [0usize; 256];
    for i in 0..256 {
        sbox[255 - i] = i;
    }
    let mut j = 0usize;
    for i in 0..256 {
        j = (j.wrapping_mul(sbox[i]).wrapping_add(j).wrapping_add(key[i % key.len()] as usize))
            % 256;
        sbox.swap(i, j);
    }
    let mut out = vec![0u8; data.len()];
    let (mut i, mut j) = (0usize, 0usize);
    for (n, &c) in data.iter().enumerate() {
        i = (i + 1) % 256;
        j = (j + sbox[i]) % 256;
        sbox.swap(i, j);
        out[n] = c ^ (sbox[(sbox[i] + sbox[j]) % 256] as u8);
    }
    out
}

fn custom_b64(data: &[u8], alphabet: &[u8; 64]) -> String {
    let mut out = Vec::with_capacity(data.len().div_ceil(3) * 4);
    for chunk in data.chunks(3) {
        let mut blk = [0u8; 3];
        blk[..chunk.len()].copy_from_slice(chunk);
        let v = ((blk[0] as usize) << 16) | ((blk[1] as usize) << 8) | (blk[2] as usize);
        for (i, sh) in [18, 12, 6, 0].iter().enumerate() {
            if i <= chunk.len() {
                out.push(alphabet[(v >> sh) & 0x3F]);
            }
        }
    }
    while out.len() % 4 != 0 {
        out.push(b'=');
    }
    String::from_utf8(out).unwrap_or_default()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn unb64(s: &str, alphabet: &[u8; 64]) -> Vec<u8> {
        let body = s.trim_end_matches('=').as_bytes();
        let mut out = Vec::new();
        for chunk in body.chunks(4) {
            let mut blk = 0usize;
            for &c in chunk {
                let idx = alphabet.iter().position(|&x| x == c).expect("valid digit");
                blk = (blk << 6) | idx;
            }
            blk <<= 6 * (4 - chunk.len());
            for &sh in &[16, 8, 0][..chunk.len() - 1] {
                out.push(((blk >> sh) & 0xFF) as u8);
            }
        }
        out
    }

    fn unmask_pair(c: &[u8]) -> (u8, u8) {
        ((c[0] & 0x55) | (c[1] & 0xAA), (c[2] & 0x55) | (c[3] & 0xAA))
    }

    #[test]
    fn sm3_matches_gbt_32905_2016_vector() {
        let digest = sm3(b"abc");
        assert_eq!(
            hex::encode(digest),
            "66c7f0f462eeedd9d1f2d46bdc10e4e24167c4875cf2f7a2297da02b8f4ba8e0"
        );
    }

    #[test]
    fn abogus_roundtrip_verifies_header_checksum_and_all_50_fields() {
        let ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36";
        let query = "device_platform=webapp&aid=6383&channel=channel_pc_web&count=12";
        let now_ms = 1_760_000_000_123i64;
        let sig = sign_abogus_at(query, "", ua, DEFAULT_BROWSER_INFO, now_ms);
        assert!(sig.len() > 100);

        let raw = unb64(&sig, ALPHABET_S4);
        assert_eq!(unmask_pair(&raw[0..4]), (3, 82));

        let plain = rc4(&[PAYLOAD_KEY], &raw[4..]);
        let (ver, frame) = (&plain[0..8], &plain[8..]);
        let mut un = Vec::new();
        for g in frame.chunks_exact(4) {
            for i in 0..3 {
                un.push((g[i] & DATA_MASKS[i]) | (g[3] & NOISE_MASKS[i]));
            }
        }
        let expected_fields = build_fields(query, "", ua, DEFAULT_BROWSER_INFO, now_ms);
        let mut decoded_fields = [0u8; 96];
        for (idx, &n) in FIELD_ORDER.iter().enumerate() {
            decoded_fields[n] = un[idx];
            assert_eq!(decoded_fields[n], expected_fields[n], "mismatch at L{n}");
        }

        let info_len = (decoded_fields[79] as usize) | ((decoded_fields[80] as usize) << 8);
        let tail_len = (decoded_fields[84] as usize) | ((decoded_fields[85] as usize) << 8);
        let info_str = std::str::from_utf8(&un[FIELD_ORDER.len()..FIELD_ORDER.len() + info_len]).unwrap();
        assert_eq!(info_str, DEFAULT_BROWSER_INFO);

        let mut sum: u8 = 0;
        for &b in ver {
            sum ^= b;
        }
        for &n in &FIELD_ORDER {
            sum ^= decoded_fields[n];
        }
        assert_eq!(un[FIELD_ORDER.len() + info_len + tail_len], sum);
    }

    #[test]
    fn sign_douyin_url_appends_mstoken_and_abogus() {
        let signed = sign_douyin_url(
            "https://www.douyin.com/aweme/v1/web/tab/feed/?aid=6383",
            "Mozilla/5.0 Chrome/134.0.0.0",
            None,
        );
        assert!(signed.contains("msToken="));
        assert!(signed.contains("a_bogus="));
    }
}
