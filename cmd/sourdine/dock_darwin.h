// Native side of the Sourdine dock bar and app activation (see dock_darwin.m).
#ifndef SD_DOCK_DARWIN_H
#define SD_DOCK_DARWIN_H

void sdDockAttach(const char *title, double width, double height, double radius);
void sdDockDragMove(void);
void sdDockDragEnd(void);
int sdDockNonActivating(void);
void sdSetAccessory(void);
void sdYieldFocus(void);
void sdInstallReopenHandler(void);
void sdLogStatusItems(void);
void sdStyleWindow(const char *title, double r, double g, double b);
void sdLimitWindow(const char *title, double minW, double minH, double maxW, double maxH);

#endif
