// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/DownloadActions.h"

#include "client/DaemonClient.h"
#include "client/SharesService.h"
#include "client/TransfersService.h"
#include "views/FileActions.h"
#include "views/UiHelpers.h"

#include <QLocale>
#include <QMessageBox>
#include <QPointer>
#include <QPushButton>

using namespace Qt::StringLiterals;

DownloadActions::DownloadActions(TransfersService *transfers, SharesService *shares,
                                 FileActions *files, QObject *parent)
    : QObject(parent)
    , m_transfers(transfers)
    , m_shares(shares)
    , m_files(files)
{
}

QString DownloadActions::sharePath(const LocalCopy &copy) const
{
    for (const Share &s : m_shares->shares()) {
        if (s.id == copy.shareId) {
            QString rel = copy.path;
            const QChar sep = s.path.contains(u'\\') ? u'\\' : u'/';
            rel.replace(u'/', sep);
            return s.path.endsWith(sep) ? s.path + rel : s.path + sep + rel;
        }
    }
    return {};
}

DownloadActions::Status DownloadActions::status(const QString &hash, qint64 size,
                                                const LocalCopy &have) const
{
    Status st;
    if (const Download *d = m_transfers->unfinished(hash, size)) {
        st.state = State::Downloading;
        st.downloadId = d->id;
        const int pct = d->size > 0 ? int(d->doneBytes * 100 / d->size) : 0;
        st.text = d->isPaused() ? tr("Download paused at %1%").arg(pct)
                                : tr("Downloading: %1%").arg(pct);
        return st;
    }
    if (have.isValid()) {
        st.state = State::Have;
        st.localPath = sharePath(have);
        st.text = tr("You already have this file: %1").arg(have.displayPath());
        return st;
    }
    if (const Download *d = m_transfers->completed(hash, size)) {
        st.state = State::Have;
        st.localPath = d->path;
        st.downloadId = d->id;
        st.text = tr("Downloaded to %1").arg(d->path);
    }
    return st;
}

bool DownloadActions::connected(QWidget *parent) const
{
    if (m_files->client()->state() == DaemonClient::State::Connected)
        return true;
    QMessageBox::warning(parent, tr("Download"), tr("Not connected to the daemon."));
    return false;
}

QString DownloadActions::chooseFolder(QWidget *parent, QWidget *anchor) const
{
    return FileActions::chooseDaemonFolder(m_files->client(), parent, anchor,
                                           tr("Download To"), m_transfers->settings().dir);
}

void DownloadActions::downloadFiles(const QList<File> &files, QWidget *parent, const QString &dir)
{
    if (files.isEmpty() || !connected(parent))
        return;
    // Files we already have or are downloading: ask before adding them again.
    QList<File> todo;
    QList<File> have;
    for (const File &f : files) {
        const Status st = status(f.hash, f.size, f.have);
        if (st.state == State::Have)
            have.append(f);
        else
            todo.append(f);
    }
    if (!have.isEmpty()) {
        QMessageBox box(QMessageBox::Question, tr("Download"),
                        have.size() == 1
                            ? tr("You already have %1.").arg(have.first().name)
                            : tr("You already have %n of these files.", nullptr, int(have.size())),
                        QMessageBox::NoButton, parent);
        if (have.size() == 1)
            box.setInformativeText(status(have.first().hash, have.first().size, have.first().have).text);
        QPushButton *again = box.addButton(tr("Download &Again"), QMessageBox::AcceptRole);
        QPushButton *skip = nullptr;
        if (!todo.isEmpty())
            skip = box.addButton(tr("&Skip Those"), QMessageBox::AcceptRole);
        box.addButton(QMessageBox::Cancel);
        box.setDefaultButton(skip ? skip : again);
        box.exec();
        if (box.clickedButton() == again)
            todo.append(have);
        else if (!skip || box.clickedButton() != skip)
            return;
    }
    if (todo.isEmpty())
        return;
    // Added one by one; errors are collected into one message.
    struct Batch
    {
        int left = 0;
        int added = 0;
        qint64 firstId = 0;
        QString firstName;
        QStringList errors;
    };
    auto batch = std::make_shared<Batch>();
    batch->left = int(todo.size());
    QPointer<QWidget> p(parent);
    for (const File &f : todo) {
        m_transfers->addFile(
            f.friendId, f.hash, f.size, f.name, dir, this,
            [this, batch, p, name = f.name](const Download *d, const RpcError *e) {
                if (e) {
                    batch->errors.append(u"%1: %2"_s.arg(name, Ui::sentence(e->message)));
                } else if (d) {
                    if (batch->added++ == 0) {
                        batch->firstId = d->id;
                        batch->firstName = d->name;
                    }
                }
                if (--batch->left > 0)
                    return;
                if (batch->added == 1)
                    Q_EMIT message(tr("Downloading %1").arg(batch->firstName));
                else if (batch->added > 1)
                    Q_EMIT message(tr("Downloading %n files", nullptr, batch->added));
                if (!batch->errors.isEmpty()) {
                    QMessageBox::warning(p, tr("Download"),
                                         tr("Couldn't download:\n%1").arg(batch->errors.join(u'\n')));
                }
            });
    }
}

void DownloadActions::downloadFolder(const QString &friendId, qint64 shareId, const QString &path,
                                     QWidget *parent, const QString &dir, bool onlyCopies)
{
    if (!connected(parent))
        return;
    QPointer<QWidget> p(parent);
    m_transfers->addFolder(friendId, shareId, path, dir, this,
                           [this, p](const DownloadFolderAdded *r, const RpcError *e) {
                               if (e) {
                                   QMessageBox::warning(p, tr("Download Folder"),
                                                        Ui::sentence(e->message));
                                   return;
                               }
                               Q_EMIT message((r->files == 1 ? tr("Downloading %1 (1 file, %2)")
                                                                  : tr("Downloading %1 (%n files, %2)", nullptr, r->files))
                                                  .arg(r->group.name,
                                                       QLocale().formattedDataSize(
                                                           r->bytes, 1, QLocale::DataSizeIecFormat)));
                           },
                           onlyCopies);
}

void DownloadActions::activateFile(const File &file, QWidget *parent)
{
    const Status st = status(file.hash, file.size, file.have);
    if (st.state == State::Downloading) {
        Q_EMIT showDownload(st.downloadId);
        return;
    }
    if (st.state == State::Have && m_files->isMapped(st.localPath)) {
        QMessageBox box(QMessageBox::Question, tr("Download"),
                        tr("You already have %1.").arg(file.name), QMessageBox::NoButton, parent);
        box.setInformativeText(st.text);
        QPushButton *open = box.addButton(tr("&Open Your Copy"), QMessageBox::AcceptRole);
        QPushButton *again = box.addButton(tr("Download &Again"), QMessageBox::AcceptRole);
        box.addButton(QMessageBox::Cancel);
        box.setDefaultButton(open);
        box.exec();
        if (box.clickedButton() == open) {
            m_files->open(st.localPath, parent);
        } else if (box.clickedButton() == again) {
            File f = file;
            f.have = {};
            // Skip the "already have" question: just asked.
            m_transfers->addFile(f.friendId, f.hash, f.size, f.name, {}, this,
                                 [this, parent = QPointer<QWidget>(parent)](const Download *d,
                                                                            const RpcError *e) {
                                     if (e)
                                         QMessageBox::warning(parent, tr("Download"),
                                                              Ui::sentence(e->message));
                                     else if (d)
                                         Q_EMIT message(tr("Downloading %1").arg(d->name));
                                 });
        }
        return;
    }
    downloadFiles({file}, parent);
}
