// SPDX-License-Identifier: GPL-3.0-or-later

#ifndef RELVIA_FSEVENTS_DARWIN_H
#define RELVIA_FSEVENTS_DARWIN_H

#include <stdint.h>

typedef struct relvia_fsevents relvia_fsevents;

// Watches everything under path and passes the changes to goFSEvents with
// handle. NULL if the watch can't be set up.
relvia_fsevents *relvia_fsevents_start(const char *path, uintptr_t handle);

// Stops and frees a watch. goFSEvents isn't running for it any more once
// this returns, nor called again.
void relvia_fsevents_stop(relvia_fsevents *w);

// Writes the path of an existing folder as the system spells it (symlinks
// resolved, letter case as on disk), as FSEvents reports it, to out, which
// holds PATH_MAX bytes. Returns 0 or an errno.
int relvia_real_dir(const char *path, char *out);

#endif
