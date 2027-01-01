//! Windows COM `IMFByteStream` + `IMFAttributes` implementation wrapping any Rust
//! `XoByteSource` (HLS `.m3u8` live feeder, HTTP-FLV -> fMP4 remuxer, HTTP Range
//! seekable reader, or in-memory `OpenData` buffer) for `MFCreateSourceReaderFromByteStream`.

#![cfg(target_os = "windows")]

use std::ffi::c_void;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::Arc;

use parking_lot::Mutex;
use windows::core::{implement, Error, Interface, IUnknown, Result, GUID, HRESULT, HSTRING, PCWSTR, PROPVARIANT, PWSTR};
use windows::Win32::Foundation::{E_FAIL, E_INVALIDARG, E_NOTIMPL, E_POINTER};
use windows::Win32::Media::MediaFoundation::{
    IMFAsyncCallback, IMFAsyncResult, IMFAttributes, IMFAttributes_Impl, IMFByteStream,
    IMFByteStream_Impl, MFCreateAsyncResult, MFCreateAttributes, MFInvokeCallback,
    MFBYTESTREAM_HAS_SLOW_SEEK, MFBYTESTREAM_IS_READABLE, MFBYTESTREAM_IS_REMOTE,
    MFBYTESTREAM_IS_SEEKABLE, MFBYTESTREAM_SEEK_ORIGIN, MF_ATTRIBUTE_TYPE,
    MF_BYTESTREAM_CONTENT_TYPE, MF_BYTESTREAM_ORIGIN_NAME, MF_E_BYTESTREAM_UNKNOWN_LENGTH,
    msoBegin, msoCurrent,
};

use crate::stream_source::XoByteSource;

/// Custom attribute GUIDs stored inside a standard MF `IMFAttributes` object attached to
/// `IMFAsyncResult` (`punkObject`) for 100% safe, zero-UB `BeginRead` -> `EndRead` handoff.
const ATTR_READ_BYTES: GUID = GUID::from_u128(0x9a41_7c2e_8f01_4d2a_b93c_1f08_7b22_0001);
const ATTR_READ_HR: GUID = GUID::from_u128(0x9a41_7c2e_8f01_4d2a_b93c_1f08_7b22_0002);

#[implement(IMFByteStream, IMFAttributes)]
pub struct XoComByteStream {
    src: Arc<dyn XoByteSource>,
    attrs: IMFAttributes,
    pos: AtomicU64,
    eos: AtomicBool,
    local_closed: AtomicBool,
    io_lock: Mutex<()>,
}

impl XoComByteStream {
    pub fn create(src: Arc<dyn XoByteSource>) -> Result<IMFByteStream> {
        let mut attrs_opt: Option<IMFAttributes> = None;
        unsafe { MFCreateAttributes(&mut attrs_opt, 4)? };
        let attrs = attrs_opt.ok_or_else(|| Error::from(E_FAIL))?;
        let mime = src.content_type();
        let ct = HSTRING::from(mime);
        let origin_ext = match mime {
            "video/mp2t" => "stream.ts",
            "video/webm" => "stream.webm",
            "video/quicktime" => "stream.mov",
            "audio/mpeg" => "stream.mp3",
            "audio/ogg" => "stream.ogg",
            "audio/mp4" => "stream.m4a",
            _ => "stream.mp4",
        };
        let origin = HSTRING::from(origin_ext);
        unsafe {
            let _ = attrs.SetString(&MF_BYTESTREAM_CONTENT_TYPE, &ct);
            let _ = attrs.SetString(&MF_BYTESTREAM_ORIGIN_NAME, &origin);
        }
        let obj = Self {
            src,
            attrs,
            pos: AtomicU64::new(0),
            eos: AtomicBool::new(false),
            local_closed: AtomicBool::new(false),
            io_lock: Mutex::new(()),
        };
        Ok(obj.into())
    }

    /// Fills `buf` completely unless true EOF is reached.
    /// CRITICAL: Media Foundation's MP4 Byte Stream Handler (`mfmp4srcsnk.dll`) treats
    /// any short read on a seekable stream (`bytes_read < cb` before EOF) as a truncated
    /// `moov`/box and fails with `0xC00D36C4 (MF_E_UNSUPPORTED_BYTESTREAM_TYPE)`!
    fn read_sync_into(&self, buf: &mut [u8]) -> Result<u32> {
        if self.local_closed.load(Ordering::Relaxed) {
            return Ok(0);
        }
        let _guard = self.io_lock.lock();
        let mut total = 0usize;
        while total < buf.len() {
            if self.local_closed.load(Ordering::Relaxed) {
                break;
            }
            let off = self.pos.load(Ordering::Relaxed);
            match self.src.read_at(off, &mut buf[total..]) {
                Ok(0) => {
                    if total == 0 {
                        self.eos.store(true, Ordering::Relaxed);
                    }
                    break;
                }
                Ok(n) => {
                    self.pos.fetch_add(n as u64, Ordering::Relaxed);
                    self.eos.store(false, Ordering::Relaxed);
                    total += n;
                }
                Err(_) => {
                    if total > 0 {
                        break;
                    }
                    return Err(Error::from(E_FAIL));
                }
            }
        }
        Ok(total as u32)
    }
}

// Note: Do NOT call `self.src.close()` in Drop or IMFByteStream::Close!
// `SharedControl` / `SourceCleanupGuard` / `close_session` owns closing the underlying
// `XoByteSource` so that retrying Stage A (DXGI) -> Stage B (Hw) -> Stage C (Sw)
// never poisons the shared byte source with `closed = true` (`0xC00D36BB`).

impl IMFByteStream_Impl for XoComByteStream_Impl {
    fn GetCapabilities(&self) -> Result<u32> {
        // CRITICAL: Windows Media Foundation's `mfmp4srcsnk.dll` (MP4/fMP4) and
        // `mfmpeg2srcsnk.dll` (MPEG-TS) BOTH require `MFBYTESTREAM_IS_SEEKABLE`
        // during probing and reject non-seekable byte streams with
        // `0xC00D36EE (MF_E_BYTESTREAM_NOT_SEEKABLE)`.
        // Our `LiveSeekableWindow` keeps the first 512 KiB + latest 4 MiB sliding
        // window in RAM so live HLS/FLV streams satisfy MF's probe/lookahead seeks.
        let mut caps = MFBYTESTREAM_IS_READABLE | MFBYTESTREAM_IS_SEEKABLE;
        if !self.src.is_seekable() {
            caps |= MFBYTESTREAM_IS_REMOTE | MFBYTESTREAM_HAS_SLOW_SEEK;
        }
        Ok(caps)
    }

    fn GetLength(&self) -> Result<u64> {
        match self.src.len() {
            Some(n) => Ok(n),
            None => Err(Error::from(MF_E_BYTESTREAM_UNKNOWN_LENGTH)),
        }
    }

    fn SetLength(&self, _qwlength: u64) -> Result<()> {
        Err(Error::from(E_NOTIMPL))
    }

    fn GetCurrentPosition(&self) -> Result<u64> {
        Ok(self.pos.load(Ordering::Relaxed))
    }

    fn SetCurrentPosition(&self, qwposition: u64) -> Result<()> {
        if let Some(len) = self.src.len() {
            if qwposition > len {
                return Err(Error::from(E_INVALIDARG));
            }
        }
        self.pos.store(qwposition, Ordering::Relaxed);
        self.eos.store(false, Ordering::Relaxed);
        Ok(())
    }

    fn IsEndOfStream(&self) -> Result<windows::Win32::Foundation::BOOL> {
        if self.eos.load(Ordering::Relaxed) {
            return Ok(true.into());
        }
        if let Some(len) = self.src.len() {
            if self.pos.load(Ordering::Relaxed) >= len {
                return Ok(true.into());
            }
        }
        Ok(false.into())
    }

    fn Read(&self, pb: *mut u8, cb: u32, pcbread: *mut u32) -> Result<()> {
        if pb.is_null() || pcbread.is_null() {
            return Err(Error::from(E_POINTER));
        }
        if cb == 0 {
            unsafe { *pcbread = 0 };
            return Ok(());
        }
        let slice = unsafe { std::slice::from_raw_parts_mut(pb, cb as usize) };
        let n = self.read_sync_into(slice)?;
        unsafe { *pcbread = n };
        Ok(())
    }

    fn BeginRead(
        &self,
        pb: *mut u8,
        cb: u32,
        pcallback: Option<&IMFAsyncCallback>,
        punkstate: Option<&IUnknown>,
    ) -> Result<()> {
        if pb.is_null() {
            return Err(Error::from(E_POINTER));
        }
        let Some(cb_iface) = pcallback else {
            return Err(Error::from(E_INVALIDARG));
        };
        let slice = unsafe { std::slice::from_raw_parts_mut(pb, cb as usize) };
        let (bytes_read, hr) = match self.read_sync_into(slice) {
            Ok(n) => (n, HRESULT(0)),
            Err(e) => (0, e.code()),
        };
        let mut st_attrs: Option<IMFAttributes> = None;
        unsafe { MFCreateAttributes(&mut st_attrs, 2)? };
        let st = st_attrs.ok_or_else(|| Error::from(E_FAIL))?;
        unsafe {
            st.SetUINT32(&ATTR_READ_BYTES, bytes_read)?;
            st.SetUINT32(&ATTR_READ_HR, hr.0 as u32)?;
        }
        let state_obj: IUnknown = st.cast()?;
        let async_res: IMFAsyncResult =
            unsafe { MFCreateAsyncResult(Some(&state_obj), cb_iface, punkstate)? };
        unsafe {
            let _ = async_res.SetStatus(hr);
            MFInvokeCallback(&async_res)?;
        }
        Ok(())
    }

    fn EndRead(&self, presult: Option<&IMFAsyncResult>) -> Result<u32> {
        let Some(res) = presult else {
            return Err(Error::from(E_INVALIDARG));
        };
        let obj = unsafe { res.GetObject()? };
        let st: IMFAttributes = obj.cast()?;
        let hr = HRESULT(unsafe { st.GetUINT32(&ATTR_READ_HR).unwrap_or(0) } as i32);
        if hr.is_err() {
            return Err(Error::from(hr));
        }
        let bytes_read = unsafe { st.GetUINT32(&ATTR_READ_BYTES)? };
        Ok(bytes_read)
    }

    fn Write(&self, _pb: *const u8, _cb: u32) -> Result<u32> {
        Err(Error::from(E_NOTIMPL))
    }

    fn BeginWrite(
        &self,
        _pb: *const u8,
        _cb: u32,
        _pcallback: Option<&IMFAsyncCallback>,
        _punkstate: Option<&IUnknown>,
    ) -> Result<()> {
        Err(Error::from(E_NOTIMPL))
    }

    fn EndWrite(&self, _presult: Option<&IMFAsyncResult>) -> Result<u32> {
        Err(Error::from(E_NOTIMPL))
    }

    fn Seek(
        &self,
        seekorigin: MFBYTESTREAM_SEEK_ORIGIN,
        llseekoffset: i64,
        _dwseekflags: u32,
    ) -> Result<u64> {
        let cur = self.pos.load(Ordering::Relaxed) as i64;
        let target = if seekorigin == msoBegin {
            llseekoffset
        } else if seekorigin == msoCurrent {
            cur.saturating_add(llseekoffset)
        } else {
            return Err(Error::from(E_INVALIDARG));
        };
        if target < 0 {
            return Err(Error::from(E_INVALIDARG));
        }
        let target_u = target as u64;
        if let Some(len) = self.src.len() {
            if target_u > len {
                return Err(Error::from(E_INVALIDARG));
            }
        }
        self.pos.store(target_u, Ordering::Relaxed);
        self.eos.store(false, Ordering::Relaxed);
        Ok(target_u)
    }

    fn Flush(&self) -> Result<()> {
        Ok(())
    }

    fn Close(&self) -> Result<()> {
        self.local_closed.store(true, Ordering::Relaxed);
        Ok(())
    }
}

// Forward all IMFAttributes methods to the inner MFCreateAttributes store so
// MFCreateSourceReaderFromByteStream can read MF_BYTESTREAM_CONTENT_TYPE.
impl IMFAttributes_Impl for XoComByteStream_Impl {
    fn GetItem(&self, guidkey: *const GUID, pvalue: *mut PROPVARIANT) -> Result<()> {
        let dst = if pvalue.is_null() { None } else { Some(pvalue) };
        unsafe { self.attrs.GetItem(guidkey, dst) }
    }
    fn GetItemType(&self, guidkey: *const GUID) -> Result<MF_ATTRIBUTE_TYPE> {
        unsafe { self.attrs.GetItemType(guidkey) }
    }
    fn CompareItem(&self, guidkey: *const GUID, value: *const PROPVARIANT) -> Result<windows::Win32::Foundation::BOOL> {
        unsafe { self.attrs.CompareItem(guidkey, value) }
    }
    fn Compare(&self, ptheirs: Option<&IMFAttributes>, matchtype: windows::Win32::Media::MediaFoundation::MF_ATTRIBUTES_MATCH_TYPE) -> Result<windows::Win32::Foundation::BOOL> {
        unsafe { self.attrs.Compare(ptheirs, matchtype) }
    }
    fn GetUINT32(&self, guidkey: *const GUID) -> Result<u32> {
        unsafe { self.attrs.GetUINT32(guidkey) }
    }
    fn GetUINT64(&self, guidkey: *const GUID) -> Result<u64> {
        unsafe { self.attrs.GetUINT64(guidkey) }
    }
    fn GetDouble(&self, guidkey: *const GUID) -> Result<f64> {
        unsafe { self.attrs.GetDouble(guidkey) }
    }
    fn GetGUID(&self, guidkey: *const GUID) -> Result<GUID> {
        unsafe { self.attrs.GetGUID(guidkey) }
    }
    fn GetStringLength(&self, guidkey: *const GUID) -> Result<u32> {
        unsafe { self.attrs.GetStringLength(guidkey) }
    }
    fn GetString(&self, guidkey: *const GUID, pwszvalue: PWSTR, cchbufsize: u32, pcchlength: *mut u32) -> Result<()> {
        let slice = if pwszvalue.is_null() || cchbufsize == 0 {
            &mut []
        } else {
            unsafe { std::slice::from_raw_parts_mut(pwszvalue.0, cchbufsize as usize) }
        };
        let len_opt = if pcchlength.is_null() { None } else { Some(pcchlength) };
        unsafe { self.attrs.GetString(guidkey, slice, len_opt) }
    }
    fn GetAllocatedString(&self, guidkey: *const GUID, ppwszvalue: *mut PWSTR, pcchlength: *mut u32) -> Result<()> {
        unsafe { self.attrs.GetAllocatedString(guidkey, ppwszvalue, pcchlength) }
    }
    fn GetBlobSize(&self, guidkey: *const GUID) -> Result<u32> {
        unsafe { self.attrs.GetBlobSize(guidkey) }
    }
    fn GetBlob(&self, guidkey: *const GUID, pbuf: *mut u8, cbbufsize: u32, pcbblobsize: *mut u32) -> Result<()> {
        let slice = if pbuf.is_null() || cbbufsize == 0 {
            &mut []
        } else {
            unsafe { std::slice::from_raw_parts_mut(pbuf, cbbufsize as usize) }
        };
        let len_opt = if pcbblobsize.is_null() { None } else { Some(pcbblobsize) };
        unsafe { self.attrs.GetBlob(guidkey, slice, len_opt) }
    }
    fn GetAllocatedBlob(&self, guidkey: *const GUID, ppbuf: *mut *mut u8, pcbsize: *mut u32) -> Result<()> {
        unsafe { self.attrs.GetAllocatedBlob(guidkey, ppbuf, pcbsize) }
    }
    fn GetUnknown(&self, guidkey: *const GUID, riid: *const GUID, ppv: *mut *mut c_void) -> Result<()> {
        let unk: IUnknown = unsafe { self.attrs.GetUnknown(guidkey)? };
        unsafe { unk.query(riid, ppv).ok() }
    }
    fn SetItem(&self, guidkey: *const GUID, value: *const PROPVARIANT) -> Result<()> {
        unsafe { self.attrs.SetItem(guidkey, value) }
    }
    fn DeleteItem(&self, guidkey: *const GUID) -> Result<()> {
        unsafe { self.attrs.DeleteItem(guidkey) }
    }
    fn DeleteAllItems(&self) -> Result<()> {
        unsafe { self.attrs.DeleteAllItems() }
    }
    fn SetUINT32(&self, guidkey: *const GUID, unvalue: u32) -> Result<()> {
        unsafe { self.attrs.SetUINT32(guidkey, unvalue) }
    }
    fn SetUINT64(&self, guidkey: *const GUID, unvalue: u64) -> Result<()> {
        unsafe { self.attrs.SetUINT64(guidkey, unvalue) }
    }
    fn SetDouble(&self, guidkey: *const GUID, fvalue: f64) -> Result<()> {
        unsafe { self.attrs.SetDouble(guidkey, fvalue) }
    }
    fn SetGUID(&self, guidkey: *const GUID, guidvalue: *const GUID) -> Result<()> {
        unsafe { self.attrs.SetGUID(guidkey, guidvalue) }
    }
    fn SetString(&self, guidkey: *const GUID, wszvalue: &PCWSTR) -> Result<()> {
        unsafe { self.attrs.SetString(guidkey, *wszvalue) }
    }
    fn SetBlob(&self, guidkey: *const GUID, pbuf: *const u8, cbbufsize: u32) -> Result<()> {
        let slice = unsafe { std::slice::from_raw_parts(pbuf, cbbufsize as usize) };
        unsafe { self.attrs.SetBlob(guidkey, slice) }
    }
    fn SetUnknown(&self, guidkey: *const GUID, punknown: Option<&IUnknown>) -> Result<()> {
        unsafe { self.attrs.SetUnknown(guidkey, punknown) }
    }
    fn LockStore(&self) -> Result<()> {
        unsafe { self.attrs.LockStore() }
    }
    fn UnlockStore(&self) -> Result<()> {
        unsafe { self.attrs.UnlockStore() }
    }
    fn GetCount(&self) -> Result<u32> {
        unsafe { self.attrs.GetCount() }
    }
    fn GetItemByIndex(&self, unindex: u32, pguidkey: *mut GUID, pvalue: *mut PROPVARIANT) -> Result<()> {
        let dst = if pvalue.is_null() { None } else { Some(pvalue) };
        unsafe { self.attrs.GetItemByIndex(unindex, pguidkey, dst) }
    }
    fn CopyAllItems(&self, pdest: Option<&IMFAttributes>) -> Result<()> {
        unsafe { self.attrs.CopyAllItems(pdest) }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::stream_source::MemoryByteSource;
    use windows::Win32::Media::MediaFoundation::{MFStartup, MFSTARTUP_FULL, MF_VERSION};

    #[test]
    fn com_bytestream_read_seek_and_content_type_work() {
        unsafe {
            let _ = MFStartup(MF_VERSION, MFSTARTUP_FULL);
        }
        let mut payload = vec![0u8; 64];
        payload[4..8].copy_from_slice(b"ftyp");
        payload[8..12].copy_from_slice(b"isom");
        let src: Arc<dyn XoByteSource> = Arc::new(MemoryByteSource::new(payload));
        let bs = XoComByteStream::create(src).expect("XoComByteStream::create failed");

        unsafe {
            assert_eq!(bs.GetLength().unwrap(), 64);
            let caps = bs.GetCapabilities().unwrap();
            assert_ne!(caps & MFBYTESTREAM_IS_READABLE, 0);
            assert_ne!(caps & MFBYTESTREAM_IS_SEEKABLE, 0);
            assert_eq!(bs.Seek(msoBegin, 4, 0).unwrap(), 4);
            let mut out = [0u8; 8];
            let mut n = 0u32;
            bs.Read(&mut out, &mut n).unwrap();
            assert_eq!(n, 8);
            assert_eq!(&out, b"ftypisom");

            let attrs: IMFAttributes = bs.cast().expect("cast IMFByteStream -> IMFAttributes");
            let mut ct_buf = [0u16; 32];
            let mut ct_len = 0u32;
            attrs
                .GetString(&MF_BYTESTREAM_CONTENT_TYPE, &mut ct_buf, Some(&mut ct_len))
                .expect("GetString MF_BYTESTREAM_CONTENT_TYPE");
            let ct = String::from_utf16_lossy(&ct_buf[..ct_len as usize]);
            assert_eq!(ct, "video/mp4");

            // Now test real MFCreateSourceReaderFromByteStream on 1.mp4!
            let sample_mp4 = std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR"))
                .join("../../../cmd/drama-preview/clips/1.mp4");
            if sample_mp4.exists() {
                let bytes = std::fs::read(&sample_mp4).unwrap();
                let src2: Arc<dyn XoByteSource> = Arc::new(MemoryByteSource::new(bytes));
                let bs2 = XoComByteStream::create(src2).unwrap();
                let mut attrs2 = None;
                windows::Win32::Media::MediaFoundation::MFCreateAttributes(&mut attrs2, 1).unwrap();
                let r1 = windows::Win32::Media::MediaFoundation::MFCreateSourceReaderFromByteStream(
                    &bs2,
                    None,
                );
                eprintln!("[test] MFCreateSourceReaderFromByteStream(None) => {:?}", r1.as_ref().map(|_| "OK"));
                r1.expect("MFCreateSourceReaderFromByteStream(None) failed");

                // Regression test for Douyin 22MB+ MP4s: wrap 1.mp4 in a source that only
                // yields at most 4096 bytes per read_at call (forcing every MF 256KiB read to
                // straddle multiple cache chunks) AND verify repeated opens don't poison src!
                struct ChunkedSource(MemoryByteSource);
                impl XoByteSource for ChunkedSource {
                    fn read_at(&self, offset: u64, dst: &mut [u8]) -> std::result::Result<usize, String> {
                        let cap = dst.len().min(4096);
                        self.0.read_at(offset, &mut dst[..cap])
                    }
                    fn len(&self) -> Option<u64> { self.0.len() }
                    fn is_seekable(&self) -> bool { true }
                    fn content_type(&self) -> &str { self.0.content_type() }
                    fn close(&self) { self.0.close(); }
                }
                let shared_src: Arc<dyn XoByteSource> =
                    Arc::new(ChunkedSource(MemoryByteSource::new(std::fs::read(&sample_mp4).unwrap())));
                for attempt in 0..2 {
                    let bs_chunked = XoComByteStream::create(shared_src.clone()).unwrap();
                    let r_chunked = windows::Win32::Media::MediaFoundation::MFCreateSourceReaderFromByteStream(
                        &bs_chunked,
                        None,
                    );
                    assert!(
                        r_chunked.is_ok(),
                        "chunked 4KiB read_at open attempt {attempt} failed: {:?}",
                        r_chunked.err()
                    );
                    drop(r_chunked);
                    drop(bs_chunked);
                }

                // Regression test for Douyin/Bili Live (0xC00D36EE MF_E_BYTESTREAM_NOT_SEEKABLE):
                // feed a live pipe (is_seekable()=false, len()=None) through LiveSeekableWindow
                // into real MFCreateSourceReaderFromByteStream!
                let pipe = crate::stream_source::LiveBytePipe::new();
                let pipe_writer = pipe.clone();
                let live_bytes = std::fs::read(&sample_mp4).unwrap();
                let feeder = std::thread::spawn(move || {
                    for chunk in live_bytes.chunks(8192) {
                        if !pipe_writer.push(chunk) {
                            break;
                        }
                    }
                    pipe_writer.finish();
                });
                struct LiveWindowSource {
                    pipe: Arc<crate::stream_source::LiveBytePipe>,
                    win: crate::stream_source::LiveSeekableWindow,
                }
                impl XoByteSource for LiveWindowSource {
                    fn read_at(&self, offset: u64, dst: &mut [u8]) -> std::result::Result<usize, String> {
                        self.win.read_at(&self.pipe, offset, dst)
                    }
                    fn len(&self) -> Option<u64> { None }
                    fn is_seekable(&self) -> bool { false }
                    fn content_type(&self) -> &str { "video/mp4" }
                    fn close(&self) { self.pipe.close(); }
                }
                let live_src: Arc<dyn XoByteSource> = Arc::new(LiveWindowSource {
                    pipe: pipe.clone(),
                    win: crate::stream_source::LiveSeekableWindow::new(),
                });
                let bs_live = XoComByteStream::create(live_src.clone()).unwrap();
                let r_live = windows::Win32::Media::MediaFoundation::MFCreateSourceReaderFromByteStream(
                    &bs_live,
                    None,
                );
                eprintln!("[test] LiveWindowSource(len=None, seek=false) => {:?}", r_live.as_ref().map(|_| "OK"));
                r_live.expect("LiveWindowSource MFCreateSourceReaderFromByteStream failed");
                live_src.close();
                let _ = feeder.join();
            }
        }
    }
}
