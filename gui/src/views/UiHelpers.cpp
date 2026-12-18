// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/UiHelpers.h"

#include "models/StatusIcon.h"

#include <QCoreApplication>
#include <QDir>
#include <QFileIconProvider>
#include <QFileInfo>
#include <QFontDatabase>
#include <QHash>
#include <QLabel>
#include <QMimeDatabase>
#include <QSpinBox>

using namespace Qt::StringLiterals;

namespace Ui {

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
    cache.insert(suffix, icon);
    return icon;
}

QIcon folderIcon()
{
    static const QIcon icon = iconProvider().icon(QAbstractFileIconProvider::Folder);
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
