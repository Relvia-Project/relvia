// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "client/MappingHealth.h"
#include "client/SharesService.h"
#include "client/TransfersService.h"
#include "views/DownloadDetailPane.h"
#include "views/FileActions.h"
#include "views/TransfersPage.h"

#include <QImage>
#include <QJsonArray>
#include <QJsonObject>
#include <QLabel>
#include <QPainter>
#include <QTabBar>
#include <QTabWidget>
#include <QTest>
#include <QTreeView>
#include <QTreeWidget>

#include <cmath>
#include <cstdlib>
#include <memory>

using namespace Qt::StringLiterals;

namespace {

QJsonObject download()
{
    return {{"id", 1},          {"name", "Track 01.mp3"}, {"hash", QString(64, u'a')},
            {"size", 1000},     {"dir", "/dl"},           {"friend", "F1"},
            {"state", "active"}, {"doneBytes", 500},      {"bytesPerSec", 100},
            {"etaSeconds", 5},  {"chunks", 4},            {"chunksDone", 2},
            {"position", 1},    {"addedAt", "2026-12-17T10:00:00Z"}};
}

} // namespace

class TestTransfersPage : public QObject
{
    Q_OBJECT

    std::unique_ptr<FakeDaemon> m_daemon;
    std::unique_ptr<DaemonClient> m_client;
    std::unique_ptr<FriendsService> m_friends;
    std::unique_ptr<SharesService> m_shares;
    std::unique_ptr<TransfersService> m_transfers;
    std::unique_ptr<MappingHealth> m_health;
    std::unique_ptr<FileActions> m_files;
    std::unique_ptr<TransfersPage> m_page;
    QTreeView *m_list = nullptr;

private Q_SLOTS:
    void init()
    {
        m_daemon = std::make_unique<FakeDaemon>();
        m_daemon->on("daemon.status", [](const QJsonValue &, bool &) {
            return QJsonObject{{"version", "9.9.9"},   {"apiVersion", 1},          {"pid", 1},
                               {"hostname", "nas"},    {"os", "linux"},            {"arch", "amd64"},
                               {"startedAt", "2026-12-17T10:00:00Z"},              {"uptimeSeconds", 5},
                               {"dataDir", "/config"}, {"pathSeparator", "/"}};
        });
        m_daemon->on("downloads.list", [](const QJsonValue &, bool &) {
            return QJsonObject{{"downloads", QJsonArray{download()}}, {"groups", QJsonArray()}, {"total", 1}};
        });
        m_daemon->on("downloads.detail", [](const QJsonValue &, bool &) {
            return QJsonObject{{"download", download()},
                               {"sources", QJsonArray()},
                               {"map", QString::fromLatin1(QByteArray("\x03\x03\x00\x00", 4).toBase64())},
                               {"cells", 4},
                               {"peers", QJsonArray()}};
        });
        QVERIFY(m_daemon->listen());
        m_client = std::make_unique<DaemonClient>();
        m_friends = std::make_unique<FriendsService>(m_client.get());
        m_shares = std::make_unique<SharesService>(m_client.get());
        m_transfers = std::make_unique<TransfersService>(m_client.get());
        m_health = std::make_unique<MappingHealth>(m_client.get());
        m_files = std::make_unique<FileActions>(m_client.get(), m_health.get());
        m_page = std::make_unique<TransfersPage>(m_client.get(), m_transfers.get(), m_friends.get(),
                                                 m_shares.get(), m_files.get());
        m_list = m_page->findChild<QTreeView *>(u"downloadsList"_s);
        QVERIFY(m_list);
        m_page->resize(1000, 600);
        m_page->show();
        QVERIFY(QTest::qWaitForWindowExposed(m_page.get()));
        m_client->setProfile(ConnectionProfile::makeLocal(m_daemon->name()));
        m_client->start();
        QTRY_COMPARE(m_list->model()->rowCount(), 1);
    }

    void cleanup()
    {
        m_page.reset();
        m_files.reset();
        m_health.reset();
        m_transfers.reset();
        m_shares.reset();
        m_friends.reset();
        m_client.reset();
        m_daemon.reset();
    }

    // The empty strip shows only for a download.
    void chunkMapNeedsASelection()
    {
        auto *map = m_page->findChild<ChunkMap *>();
        QVERIFY(map);
        QVERIFY(!map->isVisible());
        m_list->setCurrentIndex(m_list->model()->index(0, 0));
        QTRY_VERIFY(map->isVisible());
        m_list->selectionModel()->clear();
        QTRY_VERIFY(!map->isVisible());
    }

    // Uploads stay where they are while they progress and others finish,
    // unless they're sorted by speed: then they follow it.
    void uploadsStayInPlace()
    {
        auto *view = m_page->findChild<QTreeView *>(u"uploadsList"_s);
        const auto names = [view] {
            QStringList out;
            for (int i = 0; i < view->model()->rowCount(); ++i)
                out << view->model()->index(i, 0).data().toString();
            return out;
        };
        const auto notify = [this](const QList<std::pair<QString, int>> &uploads) {
            QJsonArray a;
            for (const auto &[name, speed] : uploads)
                a.append(QJsonObject{{"friend", "F1"}, {"name", name}, {"hash", name}, {"active", true},
                                     {"bytesPerSec", speed}, {"bytes", speed}});
            m_daemon->notifyAll(u"upload.progress"_s, QJsonObject{{"uploads", a}, {"bytesPerSec", 1}});
        };
        const auto speedOf = [this](const QString &name) {
            for (const Upload &u : m_transfers->uploads()) {
                if (u.name == name)
                    return u.bytesPerSec;
            }
            return -1.0;
        };
        notify({{u"b"_s, 1}, {u"a"_s, 2}, {u"c"_s, 3}});
        QTRY_COMPARE(names(), (QStringList{u"a"_s, u"b"_s, u"c"_s}));
        view->sortByColumn(2, Qt::DescendingOrder); // Sent
        QCOMPARE(names(), (QStringList{u"c"_s, u"a"_s, u"b"_s}));
        notify({{u"a"_s, 5}, {u"b"_s, 9}, {u"c"_s, 4}});
        QTRY_COMPARE(speedOf(u"b"_s), 9.0);
        QCOMPARE(names(), (QStringList{u"c"_s, u"a"_s, u"b"_s}));
        notify({{u"b"_s, 9}, {u"c"_s, 4}});
        QTRY_COMPARE(names(), (QStringList{u"c"_s, u"b"_s}));
        // A new one is sorted in.
        notify({{u"d"_s, 6}, {u"b"_s, 9}, {u"c"_s, 4}});
        QTRY_COMPARE(names(), (QStringList{u"b"_s, u"d"_s, u"c"_s}));

        view->sortByColumn(3, Qt::DescendingOrder); // Speed
        notify({{u"d"_s, 6}, {u"b"_s, 1}, {u"c"_s, 4}});
        QTRY_COMPARE(names(), (QStringList{u"d"_s, u"c"_s, u"b"_s}));
        view->sortByColumn(0, Qt::AscendingOrder); // steady again
        notify({{u"d"_s, 1}, {u"b"_s, 2}, {u"c"_s, 3}});
        QTRY_COMPARE(speedOf(u"c"_s), 3.0);
        QCOMPARE(names(), (QStringList{u"b"_s, u"c"_s, u"d"_s}));
    }

    // The daemon lists the friends who sent most first: rows don't follow.
    void sourcesStayInPlace()
    {
        QStringList order{u"F1"_s, u"F2"_s, u"F3"_s};
        m_daemon->on("downloads.detail", [&](const QJsonValue &, bool &) {
            QJsonArray sources;
            for (const QString &id : std::as_const(order))
                sources.append(QJsonObject{{"friend", id}, {"state", "active"}});
            return QJsonObject{{"download", download()}, {"sources", sources}, {"map", ""}, {"cells", 0},
                               {"peers", QJsonArray()}};
        });
        QTreeWidget *list = nullptr;
        for (auto *t : m_page->findChildren<QTreeWidget *>()) {
            if (t->accessibleName() == u"Sources"_s)
                list = t;
        }
        QVERIFY(list);
        const auto names = [list] {
            QStringList out;
            for (int i = 0; i < list->topLevelItemCount(); ++i)
                out << list->topLevelItem(i)->text(0);
            return out;
        };
        m_list->setCurrentIndex(m_list->model()->index(0, 0));
        QTRY_COMPARE(names(), order);
        order = {u"F3"_s, u"F2"_s, u"F1"_s};
        const int calls = m_daemon->callCount(u"downloads.detail"_s);
        QTRY_VERIFY(m_daemon->callCount(u"downloads.detail"_s) >= calls + 2);
        QCOMPARE(names(), (QStringList{u"F1"_s, u"F2"_s, u"F3"_s}));
        order = {u"F4"_s, u"F3"_s, u"F1"_s};
        QTRY_COMPARE(names(), (QStringList{u"F1"_s, u"F3"_s, u"F4"_s}));
    }

    // The speeds are level with the tabs' text, not on the line under them.
    void speedsAreLevelWithTheTabs()
    {
        auto *tabs = m_page->findChild<QTabWidget *>();
        QWidget *corner = tabs->cornerWidget(Qt::TopRightCorner);
        QVERIFY(corner);
        qobject_cast<QLabel *>(corner)->setText(u"Downloading at 1 MiB/s"_s);
        QTRY_VERIFY(corner->width() > 50);
        const int bar = tabs->tabBar()->mapTo(tabs, tabs->tabBar()->rect().center()).y();
        const int label = corner->mapTo(tabs, corner->rect().center()).y();
        QVERIFY2(std::abs(bar - label) <= 1, qPrintable(u"%1, %2"_s.arg(bar).arg(label)));
    }

    // The map's frame has all four sides wherever a fractional scale puts it.
    void chunkMapFrameIsWhole_data()
    {
        QTest::addColumn<qreal>("scale");
        QTest::addColumn<int>("at");
        for (qreal scale : {1.0, 1.25, 1.5, 1.75, 2.0})
            for (int at : {8, 9, 10, 11})
                QTest::addRow("%g at %d", scale, at) << scale << at;
    }
    void chunkMapFrameIsWhole()
    {
        QFETCH(qreal, scale);
        QFETCH(int, at);
        ChunkMap map;
        QPalette pal;
        pal.setColor(QPalette::Mid, Qt::red);
        pal.setColor(QPalette::Base, Qt::white);
        map.setPalette(pal);
        map.resize(101, 21);

        QImage image(QSize(260, 80), QImage::Format_RGB32);
        image.setDevicePixelRatio(scale);
        image.fill(Qt::blue);
        // As a window paints a child: clipped to the pixels inside it.
        map.render(&image, QPoint(at, at), QRegion(), QWidget::RenderFlags());
        const QRectF r(at * scale, at * scale, map.width() * scale, map.height() * scale);
        const int left = int(std::ceil(r.left())), top = int(std::ceil(r.top()));
        const int right = int(std::floor(r.right())) - 1, bottom = int(std::floor(r.bottom())) - 1;
        const QPoint mid((left + right) / 2, (top + bottom) / 2);
        QCOMPARE(image.pixelColor(left, mid.y()), QColor(Qt::red));
        QCOMPARE(image.pixelColor(right, mid.y()), QColor(Qt::red));
        QCOMPARE(image.pixelColor(mid.x(), top), QColor(Qt::red));
        QCOMPARE(image.pixelColor(mid.x(), bottom), QColor(Qt::red));
        QCOMPARE(image.pixelColor(mid), QColor(Qt::white));
        const int in = int(scale); // the line's width
        QCOMPARE(image.pixelColor(left + in, mid.y()), QColor(Qt::white));
        QCOMPARE(image.pixelColor(right - in, mid.y()), QColor(Qt::white));

        // The frame doesn't show through a translucent background.
        pal.setColor(QPalette::Base, Qt::transparent);
        map.setPalette(pal);
        image.fill(Qt::blue);
        map.render(&image, QPoint(at, at), QRegion(), QWidget::RenderFlags());
        QCOMPARE(image.pixelColor(left, mid.y()), QColor(Qt::red));
        QCOMPARE(image.pixelColor(mid), QColor(Qt::blue));
    }
};

QTEST_MAIN(TestTransfersPage)
#include "tst_transferspage.moc"
