// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/UiHelpers.h"

#include "models/StatusIcon.h"

#include <QFontDatabase>
#include <QLabel>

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

} // namespace Ui
