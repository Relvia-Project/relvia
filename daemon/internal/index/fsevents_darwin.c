// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo

#include "fsevents_darwin.h"

#include <CoreServices/CoreServices.h>
#include <dispatch/dispatch.h>
#include <errno.h>
#include <fcntl.h>
#include <stdlib.h>
#include <unistd.h>

#include "_cgo_export.h"

struct relvia_fsevents {
    FSEventStreamRef stream;
    dispatch_queue_t queue; // serial: runs the callbacks one at a time
};

static void changed(ConstFSEventStreamRef stream, void *info, size_t n, void *paths,
                    const FSEventStreamEventFlags *flags, const FSEventStreamEventId *ids)
{
    (void)stream;
    (void)ids;
    goFSEvents((uintptr_t)info, n, (char **)paths, (uint32_t *)flags);
}

relvia_fsevents *relvia_fsevents_start(const char *path, uintptr_t handle)
{
    relvia_fsevents *w = calloc(1, sizeof *w);
    if (!w)
        return NULL;
    CFStringRef dir = CFStringCreateWithFileSystemRepresentation(NULL, path);
    CFArrayRef dirs = dir ? CFArrayCreate(NULL, (const void **)&dir, 1, &kCFTypeArrayCallBacks) : NULL;
    if (dirs) {
        FSEventStreamContext context = {0, (void *)handle, NULL, NULL, NULL};
        w->stream = FSEventStreamCreate(NULL, changed, &context, dirs, kFSEventStreamEventIdSinceNow,
                                        0.2, // seconds to collect events for
                                        kFSEventStreamCreateFlagFileEvents
                                            | kFSEventStreamCreateFlagWatchRoot);
        CFRelease(dirs);
    }
    if (dir)
        CFRelease(dir);
    if (!w->stream) {
        free(w);
        return NULL;
    }
    w->queue = dispatch_queue_create("relvia.fsevents", DISPATCH_QUEUE_SERIAL);
    FSEventStreamSetDispatchQueue(w->stream, w->queue);
    if (!FSEventStreamStart(w->stream)) {
        FSEventStreamInvalidate(w->stream);
        FSEventStreamRelease(w->stream);
        dispatch_release(w->queue);
        free(w);
        return NULL;
    }
    return w;
}

static void stop_on_queue(void *arg)
{
    relvia_fsevents *w = arg;
    FSEventStreamStop(w->stream);
    FSEventStreamInvalidate(w->stream);
}

void relvia_fsevents_stop(relvia_fsevents *w)
{
    // On the callbacks' own queue, so none is running, or runs afterwards.
    dispatch_sync_f(w->queue, w, stop_on_queue);
    FSEventStreamRelease(w->stream);
    dispatch_release(w->queue);
    free(w);
}

int relvia_real_dir(const char *path, char *out)
{
    int fd = open(path, O_RDONLY | O_DIRECTORY | O_CLOEXEC);
    if (fd < 0)
        return errno;
    int err = fcntl(fd, F_GETPATH, out) < 0 ? errno : 0;
    close(fd);
    return err;
}
