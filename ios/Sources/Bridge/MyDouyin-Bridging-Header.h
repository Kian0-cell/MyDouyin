#ifndef MyDouyin_Bridging_Header_h
#define MyDouyin_Bridging_Header_h

#include <stdint.h>

extern char* MyDouyinStartCore(const char* dataDir, const char* cacheDir, const char* configJSON);
extern void MyDouyinStopCore(void);
extern void MyDouyinTrimMemory(int level);
extern void MyDouyinFreeString(char* s);

#endif /* MyDouyin_Bridging_Header_h */
