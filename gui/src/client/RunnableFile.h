// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QString>

// Whether opening a file with its default application can run code on
// this computer: a program, script, installer or shortcut. Downloads come
// from friends, so the GUI warns before opening one of these.
namespace RunnableFile {

enum class Os { Windows, MacOS, Linux };

Os currentOs();

// By name for os, plus, for the current OS other than Windows, the
// executable bit of the file at path if it exists. On Windows the
// extensions in PATHEXT count too. An existing folder isn't, except a
// macOS .app bundle.
bool isRunnable(const QString &path, Os os = currentOs());

} // namespace RunnableFile
