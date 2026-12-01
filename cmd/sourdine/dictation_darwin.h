// Native side of push-to-talk dictation (see dictation_darwin.m).
#ifndef SD_DICTATION_DARWIN_H
#define SD_DICTATION_DARWIN_H

int sdAXTrusted(void);
void sdAXPrompt(void);
int sdHotkeyStart(int keycode);
void sdHotkeyStop(void);
void sdHotkeyBusy(int busy);
int sdPaste(void);
void *sdPBSnapshot(void);
int sdPBSetText(const char *text);
int sdPBChangeCount(void);
void sdPBRestore(void *snap);
void sdPBFree(void *snap);
int sdReduceMotion(void);

// The recording pill (window code lives in dock_darwin.m).
void sdPillAttach(const char *title, double width, double height, double radius);
void sdPillShow(void);
void sdPillHide(void);
void sdPillAlpha(double alpha);
#endif
int sdKeyForV(void);
