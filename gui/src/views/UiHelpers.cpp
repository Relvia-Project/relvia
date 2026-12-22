// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/UiHelpers.h"

#include "models/StatusIcon.h"

#include <QCoreApplication>
#include <QDir>
#include <QFileIconProvider>
#include <QFileInfo>
#include <QFontDatabase>
#include <QFontMetrics>
#include <QFontMetricsF>
#include <QGuiApplication>
#include <QHash>
#include <QIconEngine>
#include <QPainter>
#include <QPainterPath>
#include <QLabel>
#include <QMimeDatabase>
#include <QSpinBox>

#include <algorithm>

using namespace Qt::StringLiterals;

namespace {

// Draws one glyph of an icon font, coloured from the current palette at
// paint time so it follows light and dark themes. Qt's own engine for the
// Windows theme icons draws the glyph as text, filling the icon's box: with
// ClearType's coloured edges and hinting that made them look jagged, and
// large beside Windows' own menus. This one fills the glyph's outline,
// antialiased, at 7/8 of the box.
class GlyphIconEngine : public QIconEngine
{
public:
    GlyphIconEngine(const QString &family, char32_t glyph)
        : m_family(family)
        , m_text(QString::fromUcs4(&glyph, 1))
    {
    }

    void paint(QPainter *painter, const QRect &rect, QIcon::Mode mode, QIcon::State) override
    {
        const int side = std::min(rect.width(), rect.height());
        const qreal em = side * 7 / 8.0;
        QFont font(m_family);
        font.setPixelSize(std::max(1, qRound(em)));
        font.setHintingPreference(QFont::PreferNoHinting);
        QPainterPath path;
        path.addText(0, 0, font, m_text);
        // The font's em square, centred in the box.
        const QPointF origin(rect.center().x() + 0.5 - em / 2,
                             rect.center().y() + 0.5 - em / 2 + QFontMetricsF(font).ascent());
        painter->save();
        painter->setRenderHint(QPainter::Antialiasing);
        painter->fillPath(path.translated(origin), color(mode));
        painter->restore();
    }

    QPixmap pixmap(const QSize &size, QIcon::Mode mode, QIcon::State state) override
    {
        return scaledPixmap(size, mode, state, 1.0);
    }

    QPixmap scaledPixmap(const QSize &size, QIcon::Mode mode, QIcon::State state, qreal scale) override
    {
        // Lists paint their rows' icons on every repaint: draw each once.
        const QString key = u"%1 %2 %3 %4 %5"_s.arg(size.width()).arg(size.height()).arg(scale)
                                .arg(int(mode)).arg(color(mode).rgba());
        if (auto it = m_cache.constFind(key); it != m_cache.cend())
            return *it;
        QPixmap pm(size * scale);
        pm.setDevicePixelRatio(scale);
        pm.fill(Qt::transparent);
        QPainter p(&pm);
        paint(&p, QRect(QPoint(), size), mode, state);
        p.end();
        if (m_cache.size() > 32)
            m_cache.clear();
        m_cache.insert(key, pm);
        return pm;
    }

    QSize actualSize(const QSize &size, QIcon::Mode, QIcon::State) override { return size; }
    QIconEngine *clone() const override { return new GlyphIconEngine(*this); }
    QString key() const override { return u"RelviaGlyph"_s; }
    bool isNull() override { return false; }

private:
    static QColor color(QIcon::Mode mode)
    {
        const QPalette palette = QGuiApplication::palette();
        return mode == QIcon::Disabled ? palette.color(QPalette::Disabled, QPalette::WindowText)
                                       : palette.color(QPalette::Active, QPalette::WindowText);
    }

    QString m_family;
    QString m_text;
    QHash<QString, QPixmap> m_cache;
};

// The Segoe Fluent Icons glyphs Qt's Windows theme uses for these icons
// (qwindowsiconengine.cpp), and ours where it has none; 0 for Qt's icon.
char32_t themeGlyph(QIcon::ThemeIcon icon)
{
    using T = QIcon::ThemeIcon;
    switch (icon) {
    case T::AddressBookNew:
        return 0xE780;
    case T::ApplicationExit:
        return 0xE8BB;
    case T::Computer:
        return 0xE7F8;
    case T::ContactNew:
        return 0xE8FA;
    case T::DialogWarning:
        return 0xE7BA;
    case T::DocumentProperties:
        return 0xE90F;
    case T::DriveHarddisk:
        return 0xEDA2;
    case T::EditCopy:
        return 0xE8C8;
    case T::EditDelete:
        return 0xE74D;
    case T::FolderOpen:
        return 0xE838;
    case T::GoDown:
        return 0xE74B;
    case T::GoUp:
        return 0xE74A;
    case T::HelpAbout:
        return 0xE946;
    case T::ListAdd:
        return 0xE710;
    case T::NetworkWired:
        return 0xE968;
    case T::ProcessStop:
        return 0xE7E8; // Power: Qt has none, and its fallback stood out
    case T::SystemSearch:
        return 0xE721;
    case T::ViewRefresh:
        return 0xE72C;
    default:
        return 0;
    }
}

} // namespace

namespace Ui {

QIcon symbolIcon(char32_t glyph, const QIcon &fallback)
{
    const QStringList installed = QFontDatabase::families();
    for (const QString &family : {u"Segoe Fluent Icons"_s, u"Segoe MDL2 Assets"_s}) {
        if (!installed.contains(family))
            continue;
        if (QFontMetrics(QFont(family)).inFontUcs4(glyph))
            return QIcon(new GlyphIconEngine(family, glyph));
    }
    return fallback;
}

QIcon themeIcon(QIcon::ThemeIcon icon)
{
    // Where the font is missing (not Windows), Qt's theme icon.
    if (const char32_t glyph = themeGlyph(icon))
        return symbolIcon(glyph, QIcon::fromTheme(icon));
    return QIcon::fromTheme(icon);
}

void makeHeading(QLabel *label, qreal scale)
{
    QFont f = label->font();
    f.setPointSizeF(f.pointSizeF() * scale);
    f.setWeight(QFont::DemiBold);
    label->setFont(f);
}

void makeSecondary(QLabel *label)
{
    QPalette p = label->palette();
    p.setColor(QPalette::WindowText, p.color(QPalette::PlaceholderText));
    // On a Base background (inside a list's frame) labels draw with Text.
    p.setColor(QPalette::Text, p.color(QPalette::PlaceholderText));
    label->setPalette(p);
}

void fixWrappedLabelWidth(QLabel *label, int width)
{
    label->setWordWrap(true);
    label->setFixedWidth(width);
    label->setFixedHeight(label->text().isEmpty() ? 0 : label->heightForWidth(width));
}

QString sentence(const QString &message)
{
    QString s = message.trimmed();
    if (s.isEmpty())
        return s;
    s[0] = s[0].toUpper();
    if (!s.endsWith(u'.') && !s.endsWith(u'!') && !s.endsWith(u'?'))
        s += u'.';
    return s;
}

QString safeFileName(const QString &name)
{
    QString s;
    for (const QChar c : name) {
        if (c.unicode() < 32 || QStringView(u"<>:\"/\\|?*").contains(c))
            s += u'_';
        else
            s += c;
    }
    s = s.trimmed();
    while (s.endsWith(u'.'))
        s.chop(1);
    return s.isEmpty() ? QStringLiteral("Relvia") : s;
}

QIcon statusDot(const QColor &color, int size)
{
    return StatusIcon::dot(color, size);
}

QFont monospaceFont()
{
    QFont font = QFontDatabase::systemFont(QFontDatabase::FixedFont);
#ifdef Q_OS_WIN
    font.setFamilies({QStringLiteral("Cascadia Mono"), QStringLiteral("Consolas"), font.family()});
#endif
    return font;
}

namespace {
QFileIconProvider &iconProvider()
{
    static QFileIconProvider provider;
    return provider;
}

// The platform's file icons are drawn by the system each time they're
// painted, which made resizing a list of results lag: copy them into
// pixmaps once, at the sizes a list row needs on any scale.
QIcon plainIcon(const QIcon &icon)
{
    QIcon plain;
    for (const int px : {16, 20, 24, 32, 48, 64}) {
        // The system answers with its own sizes for the screen's scale, and
        // a matching pixel ratio; by their pixels, Qt picks the right one.
        QPixmap pm = icon.pixmap(QSize(px, px), 1.0);
        pm.setDevicePixelRatio(1);
        plain.addPixmap(pm);
    }
    return plain.isNull() ? icon : plain;
}
} // namespace

QIcon fileIcon(const QString &name)
{
    static QHash<QString, QIcon> cache;
    const QString suffix = QFileInfo(name).suffix().toLower();
    if (auto it = cache.constFind(suffix); it != cache.cend())
        return *it;
    // The platform's icon for the file type; the file needn't exist.
    QIcon icon = iconProvider().icon(QFileInfo(QDir::temp().filePath(u"relvia-icon."_s + suffix)));
    if (icon.isNull()) {
        const QMimeType mime = QMimeDatabase().mimeTypeForFile(name, QMimeDatabase::MatchExtension);
        icon = QIcon::fromTheme(mime.iconName(), QIcon::fromTheme(mime.genericIconName()));
    }
    if (icon.isNull())
        icon = iconProvider().icon(QAbstractFileIconProvider::File);
    icon = plainIcon(icon);
    cache.insert(suffix, icon);
    return icon;
}

QIcon folderIcon()
{
    static const QIcon icon = plainIcon(iconProvider().icon(QAbstractFileIconProvider::Folder));
    return icon;
}

} // namespace Ui

QSpinBox *Ui::limitSpinBox(QWidget *parent)
{
    auto *box = new QSpinBox(parent);
    box->setRange(0, 10'000'000);
    box->setSingleStep(100);
    box->setSuffix(QCoreApplication::translate("Ui", " KiB/s"));
    box->setSpecialValueText(QCoreApplication::translate("Ui", "No limit"));
    box->setAccelerated(true);
    return box;
}

qint64 Ui::limitValue(const QSpinBox *box)
{
    return qint64(box->value()) * 1024;
}

void Ui::setLimitValue(QSpinBox *box, qint64 bytesPerSec)
{
    // Round up, so a tiny limit doesn't show as none.
    box->setValue(int(qMin<qint64>((bytesPerSec + 1023) / 1024, box->maximum())));
}
