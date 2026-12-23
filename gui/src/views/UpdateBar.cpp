// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/UpdateBar.h"

#include "client/DaemonClient.h"

#include <QApplication>
#include <QDesktopServices>
#include <QEvent>
#include <QHBoxLayout>
#include <QIcon>
#include <QLabel>
#include <QPushButton>
#include <QSettings>
#include <QStyle>
#include <QUrl>

using namespace Qt::StringLiterals;

UpdateBar::UpdateBar(DaemonClient *client, UpdateService *updates, QWidget *parent)
    : QFrame(parent)
    , m_client(client)
    , m_updates(updates)
    , m_icon(new QLabel(this))
    , m_text(new QLabel(this))
    , m_download(new QPushButton(tr("&Download…"), this))
    , m_dismiss(new QPushButton(tr("D&ismiss"), this))
{
    setObjectName(u"updateBar"_s);
    setFrameShape(QFrame::StyledPanel);
    setAutoFillBackground(true);
    applyTint();

    const int size = style()->pixelMetric(QStyle::PM_SmallIconSize);
    m_icon->setPixmap(style()->standardIcon(QStyle::SP_MessageBoxInformation).pixmap(size, size));
    m_text->setWordWrap(true);
    m_text->setTextInteractionFlags(Qt::TextSelectableByMouse);
    m_download->setToolTip(tr("Open the release page in your web browser"));

    auto *layout = new QHBoxLayout(this);
    layout->setContentsMargins(8, 4, 8, 4);
    layout->addWidget(m_icon, 0, Qt::AlignTop);
    layout->addWidget(m_text, 1);
    layout->addWidget(m_download);
    layout->addWidget(m_dismiss);

    connect(m_download, &QPushButton::clicked, this, [this] {
        if (!m_notice.url.isEmpty())
            QDesktopServices::openUrl(QUrl(m_notice.url));
    });
    connect(m_dismiss, &QPushButton::clicked, this, &UpdateBar::dismiss);
    connect(m_updates, &UpdateService::changed, this, &UpdateBar::refresh);
    connect(m_client, &DaemonClient::stateChanged, this, &UpdateBar::refresh);
    refresh();
}

// A tint of the highlight colour, readable in light and dark themes.
void UpdateBar::applyTint()
{
    const QPalette app = QApplication::palette();
    const QColor base = app.color(QPalette::Window);
    const QColor hl = app.color(QPalette::Highlight);
    const QColor tint = QColor::fromRgbF(base.redF() * 0.85 + hl.redF() * 0.15,
                                         base.greenF() * 0.85 + hl.greenF() * 0.15,
                                         base.blueF() * 0.85 + hl.blueF() * 0.15);
    if (palette().color(QPalette::Window) == tint)
        return; // also ends the change event that setting it causes
    QPalette pal; // only the background: the rest follows the application's
    pal.setColor(QPalette::Window, tint);
    setPalette(pal);
}

void UpdateBar::changeEvent(QEvent *event)
{
    QFrame::changeEvent(event);
    if (event->type() == QEvent::PaletteChange)
        applyTint();
}

QString UpdateBar::settingsKey(const char *name) const
{
    QString id = m_client->profile().id;
    id.replace(u'/', u'_').replace(u'\\', u'_');
    return u"updates/"_s + (id.isEmpty() ? u"default"_s : id) + u'/' + QLatin1StringView(name);
}

bool UpdateBar::isDismissed() const
{
    if (m_notice.security)
        return m_dismissedNow.contains(m_client->profile().id + u' ' + m_notice.latest);
    return QSettings().value(settingsKey("dismissed")).toString() == m_notice.latest;
}

void UpdateBar::refresh()
{
    m_notice = {};
    if (m_updates->isLoaded())
        m_notice = UpdateNotice::from(m_updates->status(), QApplication::applicationVersion(),
                                      m_client->profile().isLocal(), m_client->profile().name);
    const bool show = m_notice.show && !isDismissed();
    m_text->setText(m_notice.text);
    m_download->setVisible(!m_notice.url.isEmpty());
    setVisible(show);
    if (!show)
        return;
    QSettings settings;
    if (settings.value(settingsKey("notified")).toString() != m_notice.latest) {
        settings.setValue(settingsKey("notified"), m_notice.latest);
        Q_EMIT newNotice(m_notice);
    }
}

void UpdateBar::dismiss()
{
    if (m_notice.security)
        m_dismissedNow.insert(m_client->profile().id + u' ' + m_notice.latest);
    else
        QSettings().setValue(settingsKey("dismissed"), m_notice.latest);
    hide();
}
