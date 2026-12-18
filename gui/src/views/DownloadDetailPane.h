// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/Transfers.h"

#include <QWidget>

class FriendsService;
class QLabel;
class QTimer;
class QTreeWidget;
class TransfersService;

// A strip painted from a download's chunk map: each cell coloured by the
// friend its chunks came from, or by whether it's being fetched or missing.
class ChunkMap : public QWidget
{
    Q_OBJECT

public:
    explicit ChunkMap(QWidget *parent = nullptr);

    void setMap(const QByteArray &cells, const QStringList &peers);
    void clear();
    // The colour chunks from a friend are drawn in (also used in legends).
    static QColor friendColor(const QString &friendId);

    QSize sizeHint() const override;
    QSize minimumSizeHint() const override;

protected:
    void paintEvent(QPaintEvent *event) override;

private:
    QByteArray m_cells;
    QStringList m_peers;
};

// Under the downloads list: the selected download's chunk map and the
// friends it's coming from, refreshed every second while shown.
class DownloadDetailPane : public QWidget
{
    Q_OBJECT

public:
    DownloadDetailPane(TransfersService *transfers, FriendsService *friends, QWidget *parent = nullptr);

    // The download to show (0 for none).
    void setDownload(qint64 id);
    qint64 download() const { return m_id; }

protected:
    void showEvent(QShowEvent *event) override;
    void hideEvent(QHideEvent *event) override;

private:
    void refresh();
    void showDetail(const DownloadDetail &detail);
    void showNothing(const QString &message);
    QString friendName(const QString &id) const;

    TransfersService *m_transfers;
    FriendsService *m_friends;
    QLabel *m_title;
    QLabel *m_summary;
    ChunkMap *m_map;
    QTreeWidget *m_sources;
    QTimer *m_timer;
    qint64 m_id = 0;
    bool m_pending = false;
    // What was shown last: downloads not running are fetched again only
    // when they change.
    qint64 m_shownId = 0;
    QString m_shownState;
    qint64 m_shownDone = -1;
};
