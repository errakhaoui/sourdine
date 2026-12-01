// Read-only Accessibility probes for the correction watcher
// (see dictation_learn_darwin.m). Never posts events, never sets values.
#ifndef SD_DICTATION_LEARN_DARWIN_H
#define SD_DICTATION_LEARN_DARWIN_H

// Retained focused UI element (system-wide, or of app `pid` when pid > 0).
// NULL if none. *secure = 1 for secure text fields (never read those).
void *sdLearnFocus(int pid, int *secure);
// malloc'd UTF-8 value of a text element (NULL if unreadable). *caret gets
// the caret position in Unicode code points, or -1.
char *sdLearnValue(void *el, long *caret);
// 1 if the current focused element equals el.
int sdLearnSame(void *el, int pid);
void sdLearnRelease(void *el);

// Test support (in-process window; programmatic edits only).
void sdLearnTestRun(void);
void *sdLearnTestNew(int kind);
void sdLearnTestInsert(void *win, const char *s);
void sdLearnTestReplace(void *win, long loc, long len, const char *s);
void sdLearnTestClose(void *win);

#endif
