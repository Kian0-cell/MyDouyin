#ifndef XO_CORE_H
#define XO_CORE_H

#ifdef __cplusplus
extern "C" {
#endif

// Native Xo Rust Core C-ABI
char* XoCoreStart(const char* dataDir, const char* cacheDir, const char* configJSON);
void  XoCoreStop(void);
void  XoCoreTrim(int level);
void  XoCoreSuspend(void);
char* XoCoreResume(void);
void  XoCoreFreeString(char* s);
char* XoCoreVersion(void);
char* XoCoreSignDouyin(const char* query, const char* body, const char* userAgent);
char* XoCoreSignBiliWbi(const char* paramsJSON, const char* mixinKey, long long wts);

// Drop-in MyDouyinCore compatibility aliases (replaces upstream Go cmd/ioscore & cmd/tvcore)
char* MyDouyinCoreStart(const char* dataDir, const char* cacheDir, const char* configJSON);
void  MyDouyinCoreStop(void);
void  MyDouyinCoreTrim(int level);
void  MyDouyinCoreSuspend(void);
char* MyDouyinCoreResume(void);
void  MyDouyinCoreFreeString(char* s);

#ifdef __cplusplus
}
#endif

#endif // XO_CORE_H
