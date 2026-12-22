// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/SettingsDialog.h"

#include "client/DaemonClient.h"
#include "client/JsonRpcConnection.h"
#include "client/RpcError.h"
#include "views/UiHelpers.h"

#include <QApplication>
#include <QClipboard>
#include <QComboBox>
#include <QDesktopServices>
#include <QDialog>
#include <QDialogButtonBox>
#include <QFile>
#include <QFileDialog>
#include <QFormLayout>
#include <QGroupBox>
#include <QHBoxLayout>
#include <QJsonArray>
#include <QJsonObject>
#include <QLabel>
#include <QLineEdit>
#include <QMessageBox>
#include <QPlainTextEdit>
#include <QPointer>
#include <QPushButton>
#include <QScrollBar>
#include <QSysInfo>
#include <QTimer>
#include <QUrl>
#include <QVBoxLayout>

using namespace Qt::StringLiterals;

namespace {

// Lines the viewer keeps; the daemon itself keeps its last 1000.
constexpr int ViewerLines = 5000;

// The daemon's recent log, following new lines while open.
class LogViewerDialog : public QDialog
{
public:
    explicit LogViewerDialog(DaemonClient *client, QWidget *parent)
        : QDialog(parent)
        , m_client(client)
        , m_text(new QPlainTextEdit(this))
        , m_state(new QLabel(this))
    {
        setWindowTitle(tr("Daemon Log — %1").arg(client->profile().name));
        setAttribute(Qt::WA_DeleteOnClose);

        m_text->setReadOnly(true);
        m_text->setLineWrapMode(QPlainTextEdit::NoWrap);
        m_text->setMaximumBlockCount(ViewerLines);
        m_text->setFont(Ui::monospaceFont());
        Ui::makeSecondary(m_state);

        auto *copy = new QPushButton(tr("&Copy All"), this);
        connect(copy, &QPushButton::clicked, this,
                [this] { QApplication::clipboard()->setText(m_text->toPlainText()); });
        auto *save = new QPushButton(tr("&Save As…"), this);
        connect(save, &QPushButton::clicked, this, &LogViewerDialog::save);
        auto *buttons = new QDialogButtonBox(QDialogButtonBox::Close, this);
        connect(buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);

        auto *bottom = new QHBoxLayout;
        bottom->addWidget(m_state, 1);
        bottom->addWidget(copy);
        bottom->addWidget(save);
        bottom->addWidget(buttons);

        auto *layout = new QVBoxLayout(this);
        layout->addWidget(m_text, 1);
        layout->addLayout(bottom);
        resize(900, 520);

        auto *timer = new QTimer(this);
        timer->setInterval(1000);
        connect(timer, &QTimer::timeout, this, &LogViewerDialog::poll);
        timer->start();
        connect(m_client, &DaemonClient::stateChanged, this, &LogViewerDialog::poll);
        poll();
    }

private:
    void poll()
    {
        if (m_busy)
            return;
        if (m_client->state() != DaemonClient::State::Connected) {
            m_state->setText(tr("Not connected to the daemon."));
            return;
        }
        m_busy = true;
        QJsonObject params{{u"after"_s, m_after}};
        m_client->rpc()->call(
            u"log.tail"_s, params, this,
            [this](const QJsonValue &v) {
                m_busy = false;
                const QJsonObject o = v.toObject();
                const qint64 next = o.value(u"next"_s).toInteger();
                if (next < m_after) {
                    // The daemon restarted and counts from 1 again.
                    m_after = 0;
                    m_text->appendPlainText(tr("— The daemon restarted —"));
                    poll();
                    return;
                }
                append(o.value(u"lines"_s).toArray());
                m_after = next;
                m_state->setText(tr("Showing the daemon's recent log; new lines appear as they're written."));
            },
            [this](const RpcError &e) {
                m_busy = false;
                m_state->setText(Ui::sentence(e.message));
            });
    }

    void append(const QJsonArray &lines)
    {
        if (lines.isEmpty())
            return;
        QScrollBar *bar = m_text->verticalScrollBar();
        const bool atEnd = bar->value() >= bar->maximum() - 2;
        const int keep = bar->value();
        QStringList text;
        text.reserve(lines.size());
        for (const QJsonValue &l : lines)
            text << l.toObject().value(u"text"_s).toString();
        m_text->appendPlainText(text.join(u'\n'));
        bar->setValue(atEnd ? bar->maximum() : keep);
    }

    void save()
    {
        const QString name = QFileDialog::getSaveFileName(this, tr("Save Daemon Log"), u"relviad.log"_s,
                                                          tr("Log files (*.log *.txt);;All files (*)"));
        if (name.isEmpty())
            return;
        QFile f(name);
        if (!f.open(QIODevice::WriteOnly | QIODevice::Text)
            || f.write(m_text->toPlainText().toUtf8() + '\n') < 0) {
            QMessageBox::warning(this, tr("Save Daemon Log"),
                                 tr("Couldn't save %1: %2").arg(name, f.errorString()));
        }
    }

    DaemonClient *m_client;
    QPlainTextEdit *m_text;
    QLabel *m_state;
    qint64 m_after = 0;
    bool m_busy = false;
};

struct LevelChoice
{
    const char *key;
    const char *label;
};

constexpr LevelChoice Levels[] = {
    {"error", QT_TRANSLATE_NOOP("AdvancedSettingsPage", "Errors only")},
    {"warn", QT_TRANSLATE_NOOP("AdvancedSettingsPage", "Warnings and errors")},
    {"info", QT_TRANSLATE_NOOP("AdvancedSettingsPage", "Normal")},
    {"debug", QT_TRANSLATE_NOOP("AdvancedSettingsPage", "Detailed (for troubleshooting)")},
};

} // namespace

AdvancedSettingsPage::AdvancedSettingsPage(DaemonClient *client, QWidget *parent)
    : QWidget(parent)
    , m_client(client)
    , m_dataDir(new QLineEdit(this))
    , m_logDir(new QLineEdit(this))
    , m_level(new QComboBox(this))
    , m_versions(new QLabel(this))
{
    const bool local = client->profile().isLocal();
    auto folderRow = [this, local](QLineEdit *edit) {
        edit->setReadOnly(true);
        auto *row = new QHBoxLayout;
        row->addWidget(edit, 1);
        auto *button = new QPushButton(local ? tr("Open") : tr("Copy"), this);
        connect(button, &QPushButton::clicked, this, [edit, local] {
            if (edit->text().isEmpty())
                return;
            if (local)
                QDesktopServices::openUrl(QUrl::fromLocalFile(edit->text()));
            else
                QApplication::clipboard()->setText(edit->text());
        });
        row->addWidget(button);
        return row;
    };

    auto *daemonBox = new QGroupBox(tr("Daemon"), this);
    auto *form = new QFormLayout(daemonBox);
    form->addRow(tr("Data folder:"), folderRow(m_dataDir));
    form->addRow(tr("Log folder:"), folderRow(m_logDir));
    auto *where = new QLabel(local ? tr("Your identity, friends, shares and settings are kept in the data folder.")
                                   : tr("These folders are on the daemon's computer, %1.")
                                         .arg(client->profile().name),
                             this);
    Ui::makeSecondary(where);
    where->setWordWrap(true);
    form->addRow(QString(), where);

    for (const LevelChoice &l : Levels)
        m_level->addItem(tr(l.label), QString::fromLatin1(l.key));
    m_level->setEnabled(false);
    auto *viewLog = new QPushButton(tr("&View Log…"), this);
    auto *levelRow = new QHBoxLayout;
    levelRow->addWidget(m_level);
    levelRow->addWidget(viewLog);
    levelRow->addStretch(1);
    form->addRow(tr("Log detail:"), levelRow);
    auto *levelNote = new QLabel(tr("Detailed logging helps track down problems but writes much more. "
                                    "The daemon keeps this setting when it restarts."),
                                 this);
    Ui::makeSecondary(levelNote);
    levelNote->setWordWrap(true);
    form->addRow(QString(), levelNote);

    connect(m_level, &QComboBox::activated, this, &AdvancedSettingsPage::setLevel);
    connect(viewLog, &QPushButton::clicked, this, [this] { showLog(m_client, window()); });

    auto *aboutBox = new QGroupBox(tr("Versions"), this);
    auto *aboutLayout = new QVBoxLayout(aboutBox);
    m_versions->setTextInteractionFlags(Qt::TextSelectableByMouse);
    m_versions->setWordWrap(true);
    auto *copy = new QPushButton(tr("Copy &Details"), this);
    copy->setToolTip(tr("Copy the versions, to include in a bug report"));
    connect(copy, &QPushButton::clicked, this,
            [this] { QApplication::clipboard()->setText(m_versions->text()); });
    auto *copyRow = new QHBoxLayout;
    copyRow->addWidget(m_versions, 1);
    copyRow->addWidget(copy, 0, Qt::AlignTop);
    aboutLayout->addLayout(copyRow);

    auto *layout = new QVBoxLayout(this);
    layout->addWidget(daemonBox);
    layout->addWidget(aboutBox);
    layout->addStretch(1);

    m_versions->setTextFormat(Qt::PlainText);
    connect(m_client, &DaemonClient::stateChanged, this, &AdvancedSettingsPage::refresh);
    connect(m_client, &DaemonClient::statusChanged, this, &AdvancedSettingsPage::refresh);
    refresh();
}

void AdvancedSettingsPage::showLog(DaemonClient *client, QWidget *parent)
{
    auto *dlg = new LogViewerDialog(client, parent);
    dlg->show();
}

void AdvancedSettingsPage::refresh()
{
    const DaemonStatus &st = m_client->status();
    const bool connected = m_client->state() == DaemonClient::State::Connected;
    m_dataDir->setText(st.dataDir);
    m_logDir->setText(st.logDir);

    QStringList lines;
    lines << tr("Relvia %1 (%2)").arg(QApplication::applicationVersion(), QSysInfo::prettyProductName());
    if (connected && st.isValid())
        lines << tr("Daemon %1 (%2/%3) on %4").arg(st.version, st.os, st.arch, st.hostname);
    else
        lines << tr("Daemon not connected");
    m_versions->setText(lines.join(u'\n'));

    if (!connected) {
        m_level->setEnabled(false);
        return;
    }
    m_client->rpc()->call(u"log.tail"_s, QJsonObject{{u"max"_s, 1}}, this,
                          [this](const QJsonValue &v) { showLevel(v.toObject().value(u"level"_s).toString()); });
}

void AdvancedSettingsPage::showLevel(const QString &level)
{
    const int i = m_level->findData(level);
    if (i >= 0)
        m_level->setCurrentIndex(i);
    m_level->setEnabled(i >= 0);
}

void AdvancedSettingsPage::setLevel()
{
    const QString level = m_level->currentData().toString();
    m_level->setEnabled(false);
    m_client->rpc()->call(
        u"log.setLevel"_s, QJsonObject{{u"level"_s, level}}, this,
        [this](const QJsonValue &v) { showLevel(v.toObject().value(u"level"_s).toString()); },
        [this](const RpcError &e) {
            QMessageBox::warning(this, tr("Log Detail"),
                                 tr("Couldn't change the log detail: %1").arg(Ui::sentence(e.message)));
            refresh();
        });
}
