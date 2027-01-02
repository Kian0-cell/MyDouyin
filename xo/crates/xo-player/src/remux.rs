//! Pure-Rust Zero-Copy Streaming Remuxer & Decryptor (`remux`):
//! - **CENC AES-128-CTR Subsample Decryption** (ISO/IEC 23001-7 `cenc` scheme)
//! - **DASH / ISO BMFF Box Scanner & `tfdt` BaseMediaDecodeTime Patcher**
//! - **FLV Live/VOD Demuxer** (H.264/HEVC AVCC + AAC frames with CTS & sequence headers)
//! - **MPEG-TS 188-Byte Demuxer** (PAT/PMT auto-discovery + PES H.264/HEVC/AAC extraction + 33-bit PTS/DTS)

use std::collections::BTreeMap;

use aes::cipher::{KeyIvInit, StreamCipher};

type Aes128Ctr = ctr::Ctr128BE<aes::Aes128>;

// ---------------------------------------------------------------------------
// 1. CENC AES-128-CTR Subsample Decryption (ISO/IEC 23001-7)
// ---------------------------------------------------------------------------

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct CencSubsample {
    pub clear_bytes: u16,
    pub encrypted_bytes: u32,
}

/// Decrypts one CENC (`cenc` AES-128-CTR) media sample in-place across its clear/encrypted subsample pairs.
/// Accepts either an 8-byte IV (zero-padded to 16 bytes with big-endian block counter) or a full 16-byte IV.
pub fn decrypt_cenc_sample(
    key: &[u8; 16],
    iv: &[u8],
    subsamples: &[CencSubsample],
    sample: &mut [u8],
) -> Result<(), String> {
    let mut iv16 = [0u8; 16];
    match iv.len() {
        8 => iv16[..8].copy_from_slice(iv),
        16 => iv16.copy_from_slice(iv),
        other => return Err(format!("invalid CENC IV length {other} (want 8 or 16)")),
    }

    let mut cipher = Aes128Ctr::new(key.into(), (&iv16).into());
    if subsamples.is_empty() {
        cipher.apply_keystream(sample);
        return Ok(());
    }

    let mut pos = 0usize;
    for sub in subsamples {
        let clear = sub.clear_bytes as usize;
        let enc = sub.encrypted_bytes as usize;
        if pos + clear + enc > sample.len() {
            return Err("CENC subsample exceeds sample length".into());
        }
        pos += clear;
        if enc > 0 {
            cipher.apply_keystream(&mut sample[pos..pos + enc]);
            pos += enc;
        }
    }
    Ok(())
}

// ---------------------------------------------------------------------------
// 2. DASH / ISO BMFF Box Scanner & fMP4 `tfdt` Timeline Patcher
// ---------------------------------------------------------------------------

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Mp4Box {
    pub kind: [u8; 4],
    pub offset: usize,
    pub size: usize,
    pub header_len: usize,
}

/// Scans top-level or nested ISO BMFF (`ftyp`/`moov`/`sidx`/`moof`/`mdat`) boxes with zero allocations on payload.
pub fn parse_mp4_boxes(buf: &[u8]) -> Vec<Mp4Box> {
    let mut out = Vec::new();
    let mut pos = 0usize;
    while pos + 8 <= buf.len() {
        let size32 = u32::from_be_bytes([buf[pos], buf[pos + 1], buf[pos + 2], buf[pos + 3]]) as usize;
        let kind = [buf[pos + 4], buf[pos + 5], buf[pos + 6], buf[pos + 7]];
        let (size, header_len) = if size32 == 1 {
            if pos + 16 > buf.len() {
                break;
            }
            let size64 = u64::from_be_bytes([
                buf[pos + 8],
                buf[pos + 9],
                buf[pos + 10],
                buf[pos + 11],
                buf[pos + 12],
                buf[pos + 13],
                buf[pos + 14],
                buf[pos + 15],
            ]) as usize;
            (size64, 16)
        } else if size32 == 0 {
            (buf.len() - pos, 8)
        } else {
            (size32, 8)
        };
        if size < header_len || pos + size > buf.len() {
            break;
        }
        out.push(Mp4Box {
            kind,
            offset: pos,
            size,
            header_len,
        });
        pos += size;
    }
    out
}

/// Rebases `tfdt` (`baseMediaDecodeTime`) inside a DASH fMP4 `moof` segment by adding `delta_ticks`.
/// Returns the number of `tfdt` boxes updated.
pub fn patch_fmp4_tfdt(segment: &mut [u8], delta_ticks: i64) -> usize {
    let mut updated = 0usize;
    let top_boxes = parse_mp4_boxes(segment);
    for b in top_boxes {
        if &b.kind != b"moof" {
            continue;
        }
        let moof_start = b.offset + b.header_len;
        let moof_end = b.offset + b.size;
        let children = parse_mp4_boxes(&segment[moof_start..moof_end]);
        for c in children {
            if &c.kind != b"traf" {
                continue;
            }
            let traf_start = moof_start + c.offset + c.header_len;
            let traf_end = moof_start + c.offset + c.size;
            let traf_children = parse_mp4_boxes(&segment[traf_start..traf_end]);
            for tc in traf_children {
                if &tc.kind != b"tfdt" {
                    continue;
                }
                let p = traf_start + tc.offset + tc.header_len;
                if p + 8 > traf_end {
                    continue;
                }
                let version = segment[p];
                if version == 1 && p + 12 <= traf_end {
                    let cur = u64::from_be_bytes([
                        segment[p + 4],
                        segment[p + 5],
                        segment[p + 6],
                        segment[p + 7],
                        segment[p + 8],
                        segment[p + 9],
                        segment[p + 10],
                        segment[p + 11],
                    ]);
                    let next = (cur as i128 + delta_ticks as i128).max(0) as u64;
                    segment[p + 4..p + 12].copy_from_slice(&next.to_be_bytes());
                    updated += 1;
                } else if version == 0 {
                    let cur = u32::from_be_bytes([
                        segment[p + 4],
                        segment[p + 5],
                        segment[p + 6],
                        segment[p + 7],
                    ]);
                    let next = (cur as i64 + delta_ticks).clamp(0, u32::MAX as i64) as u32;
                    segment[p + 4..p + 8].copy_from_slice(&next.to_be_bytes());
                    updated += 1;
                }
            }
        }
    }
    updated
}

// ---------------------------------------------------------------------------
// 3. FLV Demuxer (H.264/HEVC Video + AAC Audio)
// ---------------------------------------------------------------------------

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum FlvMediaFrame {
    VideoConfig {
        codec_id: u8,
        data: Vec<u8>,
    },
    VideoFrame {
        codec_id: u8,
        keyframe: bool,
        dts_ms: u32,
        cts_ms: i32,
        data: Vec<u8>,
    },
    AudioConfig {
        data: Vec<u8>,
    },
    AudioFrame {
        dts_ms: u32,
        data: Vec<u8>,
    },
}

/// Streaming FLV demuxer extracting H.264/HEVC AVCC/HVCC frames and AAC audio frames.
#[derive(Default)]
pub struct FlvDemuxer {
    buf: Vec<u8>,
    header_parsed: bool,
}

impl FlvDemuxer {
    /// Resets framing state for seamless HTTP-FLV CDN reconnects so the next
    /// connection's `FLV` header and sequence headers parse cleanly.
    pub fn reset_for_reconnect(&mut self) {
        self.buf.clear();
        self.header_parsed = false;
    }

    pub fn push(&mut self, bytes: &[u8]) -> Vec<FlvMediaFrame> {
        self.buf.extend_from_slice(bytes);
        let mut out = Vec::new();

        if !self.header_parsed {
            if self.buf.len() < 13 {
                return out;
            }
            if &self.buf[0..3] != b"FLV" {
                return out;
            }
            let data_offset =
                u32::from_be_bytes([self.buf[5], self.buf[6], self.buf[7], self.buf[8]]) as usize;
            if self.buf.len() < data_offset + 4 {
                return out;
            }
            self.buf.drain(0..data_offset + 4); // skip header + PreviousTagSize0
            self.header_parsed = true;
        }

        while self.buf.len() >= 11 {
            let tag_type = self.buf[0] & 0x1F;
            let data_size =
                ((self.buf[1] as usize) << 16) | ((self.buf[2] as usize) << 8) | (self.buf[3] as usize);
            let ts_lo = ((self.buf[4] as u32) << 16) | ((self.buf[5] as u32) << 8) | (self.buf[6] as u32);
            let ts_hi = (self.buf[7] as u32) << 24;
            let dts_ms = ts_hi | ts_lo;

            let total_tag = 11 + data_size + 4; // header + payload + PreviousTagSize
            if self.buf.len() < total_tag {
                break;
            }
            let payload = &self.buf[11..11 + data_size];

            match tag_type {
                9 if payload.len() >= 5 => {
                    let is_ex = (payload[0] & 0x80) != 0;
                    if is_ex {
                        // Enhanced-FLV (E-FLV): Douyin / Bilibili 4K HEVC (`hvc1`) / AV1 (`av01`) live streams!
                        let frame_type = (payload[0] >> 4) & 0x07;
                        let pkt_type = payload[0] & 0x0F;
                        let fourcc = &payload[1..5];
                        let codec_id = match fourcc {
                            b"hvc1" => 12u8, // HEVC
                            b"av01" => 13u8, // AV1
                            b"avc1" => 7u8,  // H.264
                            _ => 0u8,
                        };
                        if codec_id != 0 {
                            match pkt_type {
                                0 => {
                                    // PacketTypeSequenceStart: AVCC / HVCC / av1C config record
                                    out.push(FlvMediaFrame::VideoConfig {
                                        codec_id,
                                        data: payload[5..].to_vec(),
                                    });
                                }
                                1 if payload.len() >= 8 => {
                                    // PacketTypeCodedFrames: 24-bit signed CompositionTime + coded frame
                                    let cts_raw = ((payload[5] as i32) << 16)
                                        | ((payload[6] as i32) << 8)
                                        | (payload[7] as i32);
                                    let cts_ms = if (cts_raw & 0x80_0000) != 0 {
                                        cts_raw | !0xFF_FFFF
                                    } else {
                                        cts_raw
                                    };
                                    out.push(FlvMediaFrame::VideoFrame {
                                        codec_id,
                                        keyframe: frame_type == 1,
                                        dts_ms,
                                        cts_ms,
                                        data: payload[8..].to_vec(),
                                    });
                                }
                                3 => {
                                    // PacketTypeCodedFramesX: zero CompositionTime offset
                                    out.push(FlvMediaFrame::VideoFrame {
                                        codec_id,
                                        keyframe: frame_type == 1,
                                        dts_ms,
                                        cts_ms: 0,
                                        data: payload[5..].to_vec(),
                                    });
                                }
                                _ => {}
                            }
                        }
                    } else {
                        let frame_type = (payload[0] >> 4) & 0x0F;
                        let codec_id = payload[0] & 0x0F;
                        let avc_pkt_type = payload[1];
                        let cts_raw = ((payload[2] as i32) << 16)
                            | ((payload[3] as i32) << 8)
                            | (payload[4] as i32);
                        // Sign-extend 24-bit CTS
                        let cts_ms = if (cts_raw & 0x80_0000) != 0 {
                            cts_raw | !0xFF_FFFF
                        } else {
                            cts_raw
                        };
                        if avc_pkt_type == 0 {
                            out.push(FlvMediaFrame::VideoConfig {
                                codec_id,
                                data: payload[5..].to_vec(),
                            });
                        } else if avc_pkt_type == 1 {
                            out.push(FlvMediaFrame::VideoFrame {
                                codec_id,
                                keyframe: frame_type == 1,
                                dts_ms,
                                cts_ms,
                                data: payload[5..].to_vec(),
                            });
                        }
                    }
                }
                8 if payload.len() >= 2 => {
                    let sound_fmt = (payload[0] >> 4) & 0x0F;
                    if sound_fmt == 10 {
                        // AAC
                        let aac_pkt_type = payload[1];
                        if aac_pkt_type == 0 {
                            out.push(FlvMediaFrame::AudioConfig {
                                data: payload[2..].to_vec(),
                            });
                        } else if aac_pkt_type == 1 {
                            out.push(FlvMediaFrame::AudioFrame {
                                dts_ms,
                                data: payload[2..].to_vec(),
                            });
                        }
                    }
                }
                _ => {}
            }
            self.buf.drain(0..total_tag);
        }
        out
    }
}

// ---------------------------------------------------------------------------
// 4. MPEG-TS 188-Byte Demuxer (PAT/PMT + PES Video/Audio Extractor)
// ---------------------------------------------------------------------------

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TsStreamKind {
    H264,
    Hevc,
    Aac,
    Other(u8),
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct TsPesPacket {
    pub pid: u16,
    pub kind: TsStreamKind,
    pub pts_90k: Option<u64>,
    pub dts_90k: Option<u64>,
    pub data: Vec<u8>,
}

/// Streaming MPEG-TS (188-byte packet) demuxer with automatic PAT/PMT PID mapping and PES assembly.
#[derive(Default)]
pub struct TsDemuxer {
    buf: Vec<u8>,
    pmt_pid: Option<u16>,
    pid_kinds: BTreeMap<u16, TsStreamKind>,
    pes_accum: BTreeMap<u16, Vec<u8>>,
}

impl TsDemuxer {
    pub fn push(&mut self, bytes: &[u8]) -> Vec<TsPesPacket> {
        self.buf.extend_from_slice(bytes);
        let mut out = Vec::new();

        while self.buf.len() >= 188 {
            if self.buf[0] != 0x47 {
                if let Some(pos) = self.buf.iter().position(|&b| b == 0x47) {
                    self.buf.drain(0..pos);
                } else {
                    self.buf.clear();
                    break;
                }
                continue;
            }
            let pkt: [u8; 188] = self.buf[..188].try_into().unwrap();
            self.buf.drain(0..188);

            let pusi = (pkt[1] & 0x40) != 0;
            let pid = (((pkt[1] & 0x1F) as u16) << 8) | (pkt[2] as u16);
            let afc = (pkt[3] >> 4) & 0x03;
            let mut offset = 4usize;
            if afc == 2 || afc == 0 {
                continue;
            }
            if afc == 3 {
                let af_len = pkt[4] as usize;
                offset = 5 + af_len;
                if offset >= 188 {
                    continue;
                }
            }
            let payload = &pkt[offset..188];

            if pid == 0 {
                self.parse_pat(payload, pusi);
                continue;
            }
            if Some(pid) == self.pmt_pid {
                self.parse_pmt(payload, pusi);
                continue;
            }

            if let Some(&kind) = self.pid_kinds.get(&pid) {
                if pusi {
                    if let Some(prev) = self.pes_accum.remove(&pid) {
                        if let Some(pes) = decode_pes(pid, kind, &prev) {
                            out.push(pes);
                        }
                    }
                    self.pes_accum.insert(pid, payload.to_vec());
                } else if let Some(acc) = self.pes_accum.get_mut(&pid) {
                    acc.extend_from_slice(payload);
                }
            }
        }
        out
    }

    pub fn flush(&mut self) -> Vec<TsPesPacket> {
        let mut out = Vec::new();
        let keys: Vec<u16> = self.pes_accum.keys().copied().collect();
        for pid in keys {
            if let (Some(buf), Some(&kind)) = (self.pes_accum.remove(&pid), self.pid_kinds.get(&pid)) {
                if let Some(pes) = decode_pes(pid, kind, &buf) {
                    out.push(pes);
                }
            }
        }
        out
    }

    fn parse_pat(&mut self, mut payload: &[u8], pusi: bool) {
        if pusi && !payload.is_empty() {
            let ptr = payload[0] as usize;
            if 1 + ptr >= payload.len() {
                return;
            }
            payload = &payload[1 + ptr..];
        }
        if payload.len() < 12 || payload[0] != 0x00 {
            return;
        }
        let sec_len = ((((payload[1] & 0x0F) as usize) << 8) | (payload[2] as usize)).min(payload.len().saturating_sub(3));
        let mut i = 8usize;
        let end = (3 + sec_len).saturating_sub(4).min(payload.len());
        while i + 4 <= end {
            let prog_num = ((payload[i] as u16) << 8) | (payload[i + 1] as u16);
            let pid = (((payload[i + 2] & 0x1F) as u16) << 8) | (payload[i + 3] as u16);
            if prog_num != 0 {
                self.pmt_pid = Some(pid);
                break;
            }
            i += 4;
        }
    }

    fn parse_pmt(&mut self, mut payload: &[u8], pusi: bool) {
        if pusi && !payload.is_empty() {
            let ptr = payload[0] as usize;
            if 1 + ptr >= payload.len() {
                return;
            }
            payload = &payload[1 + ptr..];
        }
        if payload.len() < 16 || payload[0] != 0x02 {
            return;
        }
        let sec_len = ((((payload[1] & 0x0F) as usize) << 8) | (payload[2] as usize)).min(payload.len().saturating_sub(3));
        let prog_info_len = (((payload[10] & 0x0F) as usize) << 8) | (payload[11] as usize);
        let mut i = 12 + prog_info_len;
        let end = (3 + sec_len).saturating_sub(4).min(payload.len());
        while i + 5 <= end {
            let stream_type = payload[i];
            let es_pid = (((payload[i + 1] & 0x1F) as u16) << 8) | (payload[i + 2] as u16);
            let es_info_len = (((payload[i + 3] & 0x0F) as usize) << 8) | (payload[i + 4] as usize);
            let kind = match stream_type {
                0x1B => TsStreamKind::H264,
                0x24 => TsStreamKind::Hevc,
                0x0F => TsStreamKind::Aac,
                other => TsStreamKind::Other(other),
            };
            self.pid_kinds.insert(es_pid, kind);
            i += 5 + es_info_len;
        }
    }
}

fn decode_pes(pid: u16, kind: TsStreamKind, buf: &[u8]) -> Option<TsPesPacket> {
    if buf.len() < 9 || buf[0] != 0 || buf[1] != 0 || buf[2] != 1 {
        return None;
    }
    let flags = buf[7];
    let hdr_len = buf[8] as usize;
    if 9 + hdr_len > buf.len() {
        return None;
    }
    let mut pts = None;
    let mut dts = None;
    if (flags & 0x80) != 0 && hdr_len >= 5 {
        pts = Some(parse_ts_33bit(&buf[9..14]));
    }
    if (flags & 0xC0) == 0xC0 && hdr_len >= 10 {
        dts = Some(parse_ts_33bit(&buf[14..19]));
    }
    Some(TsPesPacket {
        pid,
        kind,
        pts_90k: pts,
        dts_90k: dts,
        data: buf[9 + hdr_len..].to_vec(),
    })
}

fn parse_ts_33bit(b: &[u8]) -> u64 {
    (((b[0] as u64 & 0x0E) << 29)
        | ((b[1] as u64) << 22)
        | (((b[2] as u64) & 0xFE) << 14)
        | ((b[3] as u64) << 7)
        | ((b[4] as u64) >> 1))
        & ((1u64 << 33) - 1)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn cenc_aes128_ctr_subsample_roundtrip_works() {
        let key = [0x11u8; 16];
        let iv8 = [0x22u8; 8];
        let original = b"CLEAR_HDR__SECRET_NALU_PAYLOAD_1234567890".to_vec();
        let subs = vec![CencSubsample {
            clear_bytes: 11,
            encrypted_bytes: (original.len() - 11) as u32,
        }];
        let mut buf = original.clone();
        // Encrypt with CTR (symmetric)
        decrypt_cenc_sample(&key, &iv8, &subs, &mut buf).unwrap();
        assert_eq!(&buf[..11], b"CLEAR_HDR__");
        assert_ne!(&buf[11..], &original[11..]);
        // Decrypt back
        decrypt_cenc_sample(&key, &iv8, &subs, &mut buf).unwrap();
        assert_eq!(buf, original);
    }

    #[test]
    fn dash_fmp4_box_scan_and_tfdt_rebase_work() {
        // Build minimal moof -> traf -> tfdt (version=1, baseMediaDecodeTime=90000)
        let mut tfdt = Vec::new();
        tfdt.extend_from_slice(&20u32.to_be_bytes());
        tfdt.extend_from_slice(b"tfdt");
        tfdt.extend_from_slice(&[1, 0, 0, 0]);
        tfdt.extend_from_slice(&90_000u64.to_be_bytes());

        let mut traf = Vec::new();
        traf.extend_from_slice(&((8 + tfdt.len()) as u32).to_be_bytes());
        traf.extend_from_slice(b"traf");
        traf.extend_from_slice(&tfdt);

        let mut moof = Vec::new();
        moof.extend_from_slice(&((8 + traf.len()) as u32).to_be_bytes());
        moof.extend_from_slice(b"moof");
        moof.extend_from_slice(&traf);

        let boxes = parse_mp4_boxes(&moof);
        assert_eq!(boxes.len(), 1);
        assert_eq!(&boxes[0].kind, b"moof");

        let count = patch_fmp4_tfdt(&mut moof, 45_000);
        assert_eq!(count, 1);
        let new_val = u64::from_be_bytes(moof[moof.len() - 8..].try_into().unwrap());
        assert_eq!(new_val, 135_000);
    }

    #[test]
    fn flv_demuxer_extracts_avc_config_keyframe_and_aac() {
        let mut flv = Vec::new();
        flv.extend_from_slice(b"FLV");
        flv.push(1); // version
        flv.push(5); // audio + video
        flv.extend_from_slice(&9u32.to_be_bytes());
        flv.extend_from_slice(&0u32.to_be_bytes()); // PrevTagSize0

        let mut push_tag = |tag_type: u8, ts: u32, payload: &[u8]| {
            flv.push(tag_type);
            let len = payload.len() as u32;
            flv.push(((len >> 16) & 0xFF) as u8);
            flv.push(((len >> 8) & 0xFF) as u8);
            flv.push((len & 0xFF) as u8);
            flv.push(((ts >> 16) & 0xFF) as u8);
            flv.push(((ts >> 8) & 0xFF) as u8);
            flv.push((ts & 0xFF) as u8);
            flv.push(((ts >> 24) & 0xFF) as u8);
            flv.extend_from_slice(&[0, 0, 0]);
            flv.extend_from_slice(payload);
            flv.extend_from_slice(&((11 + len)).to_be_bytes());
        };

        // Video AVC sequence header
        push_tag(9, 0, &[0x17, 0x00, 0, 0, 0, 0x01, 0x64, 0x00, 0x28]);
        // Video AVC keyframe with CTS=33ms
        push_tag(9, 100, &[0x17, 0x01, 0, 0, 33, 0xAA, 0xBB]);
        // Audio AAC raw frame
        push_tag(8, 120, &[0xAF, 0x01, 0xDE, 0xAD]);

        let mut d = FlvDemuxer::default();
        let frames = d.push(&flv);
        assert_eq!(frames.len(), 3);
        assert!(matches!(frames[0], FlvMediaFrame::VideoConfig { codec_id: 7, .. }));
        assert!(matches!(
            frames[1],
            FlvMediaFrame::VideoFrame {
                keyframe: true,
                dts_ms: 100,
                cts_ms: 33,
                ..
            }
        ));
        assert!(matches!(frames[2], FlvMediaFrame::AudioFrame { dts_ms: 120, .. }));
    }

    #[test]
    fn ts_demuxer_maps_pat_pmt_and_extracts_h264_pes() {
        let mut ts = Vec::new();

        // 1. PAT packet (PID 0 -> PMT PID 0x100)
        let mut pat = [0xFFu8; 188];
        pat[0] = 0x47;
        pat[1] = 0x40;
        pat[2] = 0x00;
        pat[3] = 0x10;
        pat[4] = 0x00; // pointer
        pat[5] = 0x00; // table_id PAT
        pat[6] = 0xB0;
        pat[7] = 13; // section_length (5 + 4 + 4 CRC)
        pat[13] = 0x00;
        pat[14] = 0x01; // program 1
        pat[15] = 0xE1;
        pat[16] = 0x00; // PMT PID 0x0100
        ts.extend_from_slice(&pat);

        // 2. PMT packet (PID 0x100 -> H264 PID 0x101)
        let mut pmt = [0xFFu8; 188];
        pmt[0] = 0x47;
        pmt[1] = 0x41;
        pmt[2] = 0x00;
        pmt[3] = 0x10;
        pmt[4] = 0x00;
        pmt[5] = 0x02; // table_id PMT
        pmt[6] = 0xB0;
        pmt[7] = 18; // section_length (9 + 5 + 4 CRC)
        pmt[15] = 0xF0;
        pmt[16] = 0x00; // program_info_length = 0
        pmt[17] = 0x1B; // H.264
        pmt[18] = 0xE1;
        pmt[19] = 0x01; // PID 0x101
        pmt[20] = 0xF0;
        pmt[21] = 0x00; // es_info_length = 0
        ts.extend_from_slice(&pmt);

        // 3. PES packet on PID 0x101
        let mut pes_pkt = [0x00u8; 188];
        pes_pkt[0] = 0x47;
        pes_pkt[1] = 0x41;
        pes_pkt[2] = 0x01;
        pes_pkt[3] = 0x10;
        pes_pkt[4..7].copy_from_slice(&[0x00, 0x00, 0x01]);
        pes_pkt[7] = 0xE0; // video stream
        pes_pkt[11] = 0x00; // no PTS/DTS
        pes_pkt[12] = 0x00; // header len 0
        pes_pkt[13..19].copy_from_slice(&[0x00, 0x00, 0x00, 0x01, 0x67, 0x42]);
        ts.extend_from_slice(&pes_pkt);

        let mut demux = TsDemuxer::default();
        let mut packets = demux.push(&ts);
        packets.extend(demux.flush());
        assert_eq!(packets.len(), 1);
        assert_eq!(packets[0].pid, 0x101);
        assert_eq!(packets[0].kind, TsStreamKind::H264);
        assert_eq!(&packets[0].data[..6], &[0x00, 0x00, 0x00, 0x01, 0x67, 0x42]);
    }
}
