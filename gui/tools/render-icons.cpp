// SPDX-License-Identifier: GPL-3.0-or-later
// Renders the app icon (views/AppIcon) to the files packaging needs:
// relvia-<size>.png for the Linux icon theme and AppImage, relvia.ico for
// Windows and relvia.icns for macOS. Run after changing the logo:
//
//   cmake --build <dir> --target relvia-render-icons
//   <dir>/relvia-render-icons ../packaging/icons
#include "views/AppIcon.h"

#include <QBuffer>
#include <QDir>
#include <QFile>
#include <QGuiApplication>
#include <QImage>
#include <QPainter>
#include <QtEndian>

#include <cstdio>
#include <utility>

using namespace Qt::StringLiterals;

namespace {

QImage render(int size)
{
    QImage img(size, size, QImage::Format_ARGB32_Premultiplied);
    img.fill(Qt::transparent);
    QPainter p(&img);
    p.setRenderHint(QPainter::Antialiasing);
    AppIcon::paint(&p, QRectF(0, 0, size, size));
    p.end();
    return img;
}

QByteArray png(const QImage &img)
{
    QByteArray data;
    QBuffer buf(&data);
    buf.open(QIODevice::WriteOnly);
    img.save(&buf, "PNG");
    return data;
}

// An .ico holding PNG images (Windows Vista and later read them).
bool writeIco(const QString &path, const QList<int> &sizes)
{
    QList<QByteArray> images;
    for (int s : sizes)
        images << png(render(s));
    QByteArray out;
    auto u16 = [&out](quint16 v) {
        v = qToLittleEndian(v);
        out.append(reinterpret_cast<const char *>(&v), 2);
    };
    auto u32 = [&out](quint32 v) {
        v = qToLittleEndian(v);
        out.append(reinterpret_cast<const char *>(&v), 4);
    };
    u16(0); // reserved
    u16(1); // icon
    u16(quint16(sizes.size()));
    quint32 offset = 6 + 16 * sizes.size();
    for (int i = 0; i < sizes.size(); ++i) {
        const int s = sizes[i];
        out.append(char(s >= 256 ? 0 : s)); // width, 0 = 256
        out.append(char(s >= 256 ? 0 : s)); // height
        out.append(char(0));                // palette size
        out.append(char(0));                // reserved
        u16(1);                             // colour planes
        u16(32);                            // bits per pixel
        u32(quint32(images[i].size()));
        u32(offset);
        offset += images[i].size();
    }
    for (const QByteArray &img : images)
        out.append(img);
    QFile f(path);
    return f.open(QIODevice::WriteOnly) && f.write(out) == out.size();
}

// An .icns holding PNG images. The types are for sizes in pixels: ic11 is
// 16 points at double density, and so on.
bool writeIcns(const QString &path)
{
    QByteArray body;
    const auto u32 = [](quint32 v) {
        v = qToBigEndian(v);
        return QByteArray(reinterpret_cast<const char *>(&v), 4);
    };
    const std::pair<const char *, int> types[] = {{"ic11", 32},  {"ic12", 64},  {"ic07", 128}, {"ic13", 256},
                                                  {"ic08", 256}, {"ic14", 512}, {"ic09", 512}, {"ic10", 1024}};
    for (const auto &[type, size] : types) {
        const QByteArray img = png(render(size));
        body += type + u32(quint32(img.size() + 8)) + img;
    }
    QFile f(path);
    const QByteArray out = "icns" + u32(quint32(body.size() + 8)) + body;
    return f.open(QIODevice::WriteOnly) && f.write(out) == out.size();
}

} // namespace

int main(int argc, char **argv)
{
    qputenv("QT_QPA_PLATFORM", "offscreen");
    QGuiApplication app(argc, argv);
    const QStringList args = app.arguments();
    if (args.size() != 2) {
        std::fprintf(stderr, "usage: relvia-render-icons OUTDIR\n");
        return 2;
    }
    const QDir dir(args[1]);
    if (!dir.mkpath(u"."_s)) {
        std::fprintf(stderr, "can't create %s\n", qPrintable(args[1]));
        return 1;
    }
    for (int s : {16, 22, 24, 32, 48, 64, 128, 256, 512}) {
        if (!render(s).save(dir.filePath(u"relvia-%1.png"_s.arg(s)))) {
            std::fprintf(stderr, "can't write the %d px icon\n", s);
            return 1;
        }
    }
    if (!writeIco(dir.filePath(u"relvia.ico"_s), {16, 20, 24, 32, 40, 48, 64, 256})) {
        std::fprintf(stderr, "can't write relvia.ico\n");
        return 1;
    }
    if (!writeIcns(dir.filePath(u"relvia.icns"_s))) {
        std::fprintf(stderr, "can't write relvia.icns\n");
        return 1;
    }
    return 0;
}
