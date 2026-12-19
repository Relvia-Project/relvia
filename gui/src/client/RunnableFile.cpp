// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/RunnableFile.h"

#include <QFileInfo>
#include <QSet>

using namespace Qt::StringLiterals;

namespace RunnableFile {

namespace {

// Types that run something when opened (all lower case, no dot).
const QSet<QString> &windowsTypes()
{
    static const QSet<QString> types{
        // Programs and screen savers.
        u"exe"_s, u"com"_s, u"scr"_s, u"pif"_s, u"cpl"_s,
        // Scripts.
        u"bat"_s, u"cmd"_s, u"ps1"_s, u"psm1"_s, u"psd1"_s, u"ps1xml"_s, u"psc1"_s, u"vb"_s, u"vbs"_s,
        u"vbe"_s, u"js"_s, u"jse"_s, u"wsf"_s, u"wsh"_s, u"wsc"_s, u"hta"_s, u"msh"_s, u"jar"_s,
        // Installers and packages.
        u"msi"_s, u"msp"_s, u"mst"_s, u"appx"_s, u"appxbundle"_s, u"msix"_s, u"msixbundle"_s,
        u"application"_s, u"appref-ms"_s, u"xbap"_s, u"gadget"_s,
        // Shortcuts, which can point anywhere, and other things that run
        // or change the system.
        u"lnk"_s, u"url"_s, u"scf"_s, u"settingcontent-ms"_s, u"msc"_s, u"reg"_s, u"inf"_s, u"chm"_s,
    };
    return types;
}

const QSet<QString> &macTypes()
{
    static const QSet<QString> types{
        u"app"_s, u"command"_s, u"tool"_s, u"terminal"_s, u"pkg"_s, u"mpkg"_s, u"workflow"_s,
        u"scpt"_s, u"applescript"_s, u"sh"_s, u"jar"_s,
    };
    return types;
}

const QSet<QString> &linuxTypes()
{
    static const QSet<QString> types{
        u"desktop"_s, u"sh"_s, u"bash"_s, u"run"_s, u"bin"_s, u"appimage"_s, u"jar"_s,
    };
    return types;
}

} // namespace

Os currentOs()
{
#if defined(Q_OS_WIN)
    return Os::Windows;
#elif defined(Q_OS_MACOS)
    return Os::MacOS;
#else
    return Os::Linux;
#endif
}

bool isRunnable(const QString &path, Os os)
{
    QString name = QFileInfo(path).fileName();
    if (os == Os::Windows) {
        // Windows ignores trailing dots and spaces: "setup.exe. " is an exe.
        while (name.endsWith(u'.') || name.endsWith(u' '))
            name.chop(1);
    }
    const qsizetype dot = name.lastIndexOf(u'.');
    const QString ext = dot > 0 ? name.mid(dot + 1).toLower() : QString();

    // Opening a folder shows it, except for a macOS app bundle.
    if (os == currentOs() && QFileInfo(path).isDir())
        return os == Os::MacOS && ext == u"app"_s;

    switch (os) {
    case Os::Windows: {
        if (windowsTypes().contains(ext))
            return true;
        if (ext.isEmpty() || currentOs() != Os::Windows)
            return false;
        // Whatever this computer runs by extension (Python, ...).
        const QString pathExt = qEnvironmentVariable("PATHEXT");
        for (QStringView e : QStringView(pathExt).split(u';', Qt::SkipEmptyParts)) {
            if (e.startsWith(u'.') && e.mid(1).compare(ext, Qt::CaseInsensitive) == 0)
                return true;
        }
        return false;
    }
    case Os::MacOS:
    case Os::Linux: {
        if ((os == Os::MacOS ? macTypes() : linuxTypes()).contains(ext))
            return true;
        if (os != currentOs())
            return false;
        const QFileInfo info(path);
        return info.isFile() && info.isExecutable();
    }
    }
    return false;
}

} // namespace RunnableFile
