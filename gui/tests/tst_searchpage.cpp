// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/DaemonClient.h"
#include "client/FileLists.h"
#include "client/FriendsService.h"
#include "client/MappingHealth.h"
#include "client/SharesService.h"
#include "client/TransfersService.h"
#include "views/AppSettings.h"
#include "views/DownloadActions.h"
#include "views/FileActions.h"
#include "views/SearchPage.h"

#include <QCheckBox>
#include <QComboBox>
#include <QJsonArray>
#include <QJsonObject>
#include <QLabel>
#include <QLineEdit>
#include <QSettings>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>
#include <QTreeView>

#include <memory>

using namespace Qt::StringLiterals;

namespace {

QJsonObject file(const QString &name, const QString &path = {})
{
    return {{"name", name}, {"path", path}, {"size", 10}, {"hash", QString(64, name.at(0).toLower())}, {"kind", "audio"}};
}

QJsonObject entry(const QString &path, bool whole, int files, qint64 from)
{
    return {{"friend", "F1"}, {"online", true}, {"shareId", 3}, {"shareName", "Music"}, {"path", path},
            {"whole", whole}, {"seenAt", "2026-12-24T10:00:00Z"}, {"files", files}, {"bytes", 10 * files},
            {"have", 0}, {"from", from}, {"to", from + 5}};
}

} // namespace

// The Search page while there's no search: what friends added lately.
class TestSearchPage : public QObject
{
    Q_OBJECT

    QTemporaryDir m_settingsDir;
    std::unique_ptr<FakeDaemon> m_daemon;
    std::unique_ptr<DaemonClient> m_client;
    std::unique_ptr<FriendsService> m_friends;
    std::unique_ptr<FileListService> m_lists;
    std::unique_ptr<SharesService> m_shares;
    std::unique_ptr<TransfersService> m_transfers;
    std::unique_ptr<MappingHealth> m_health;
    std::unique_ptr<FileActions> m_files;
    std::unique_ptr<DownloadActions> m_downloads;
    std::unique_ptr<SearchPage> m_page;
    QJsonArray m_features;
    QJsonArray m_entries;
    QJsonObject m_asked; // the last news.list request
    QTreeView *m_news = nullptr;

    QStringList rows(const QModelIndex &parent = {}) const
    {
        QStringList out;
        for (int i = 0; i < m_news->model()->rowCount(parent); ++i)
            out << m_news->model()->index(i, 0, parent).data().toString();
        return out;
    }

    bool showsText(const QString &text) const
    {
        const auto labels = m_page->findChildren<QLabel *>();
        return std::any_of(labels.begin(), labels.end(),
                           [&](const QLabel *l) { return l->isVisible() && l->text().contains(text); });
    }

    void start()
    {
        m_client->start();
        QVERIFY(QTest::qWaitFor([&] { return m_friends->isLoaded() && m_lists->isConnected(); }, 10000));
    }

private Q_SLOTS:
    void initTestCase()
    {
        QVERIFY(m_settingsDir.isValid()); // not the real settings
        QSettings::setDefaultFormat(QSettings::IniFormat);
        QSettings::setPath(QSettings::IniFormat, QSettings::UserScope, m_settingsDir.path());
    }

    void init()
    {
        m_features = {"news"};
        QJsonObject single = entry(u"Old"_s, false, 1, 300);
        single.insert("file", file(u"b-side.mp3"_s));
        m_entries = {entry(u"Rock/Album"_s, true, 2, 100), single, entry(u"Old"_s, false, 3, 200),
                     entry({}, true, 4, 50)};
        m_asked = {};
        m_daemon = std::make_unique<FakeDaemon>();
        m_daemon->on("daemon.status", [this](const QJsonValue &, bool &) {
            return QJsonObject{{"version", "9.9.9"},   {"apiVersion", 1},          {"pid", 1},
                               {"hostname", "nas"},    {"os", "linux"},            {"arch", "amd64"},
                               {"startedAt", "2026-12-17T10:00:00Z"},              {"uptimeSeconds", 5},
                               {"dataDir", "/config"}, {"pathSeparator", "/"},     {"features", m_features}};
        });
        m_daemon->on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        m_daemon->on("identity.get", [](const QJsonValue &, bool &) { return QJsonObject{{"name", "Me"}}; });
        m_daemon->on("friends.list", [](const QJsonValue &, bool &) {
            return QJsonArray{QJsonObject{{"id", "F1"}, {"name", "Alice"}, {"state", "online"}, {"listState", "synced"}}};
        });
        m_daemon->on("friends.requests", [](const QJsonValue &, bool &) { return QJsonArray(); });
        m_daemon->on("friends.getSettings", [](const QJsonValue &, bool &) { return QJsonObject(); });
        m_daemon->on("shares.list", [](const QJsonValue &, bool &) { return QJsonArray(); });
        m_daemon->on("downloads.list", [](const QJsonValue &, bool &) { return QJsonObject(); });
        m_daemon->on("downloads.getSettings", [](const QJsonValue &, bool &) { return QJsonObject(); });
        m_daemon->on("uploads.list", [](const QJsonValue &, bool &) { return QJsonObject(); });
        m_daemon->on("news.list", [this](const QJsonValue &p, bool &) {
            m_asked = p.toObject();
            return QJsonObject{{"entries", m_entries}};
        });
        // Two pages.
        m_daemon->on("news.files", [](const QJsonValue &p, bool &) {
            const QJsonArray all{file(u"one.flac"_s, u"CD1"_s), file(u"two.flac"_s)};
            return QJsonObject{{"files", QJsonArray{all.at(p.toObject().value("offset").toInt())}}, {"total", 2}};
        });
        m_daemon->on("search.query", [](const QJsonValue &, bool &) {
            return QJsonObject{{"total", 1}, {"results", QJsonArray{QJsonObject{{"name", "found.mkv"}, {"hash", "aa"},
                {"locations", QJsonArray{QJsonObject{{"friend", "F1"}, {"name", "found.mkv"}}}}}}}};
        });
        QVERIFY(m_daemon->listen());

        m_client = std::make_unique<DaemonClient>();
        m_client->setProfile(ConnectionProfile::makeLocal(m_daemon->name()));
        m_friends = std::make_unique<FriendsService>(m_client.get());
        m_lists = std::make_unique<FileListService>(m_client.get());
        m_shares = std::make_unique<SharesService>(m_client.get());
        m_transfers = std::make_unique<TransfersService>(m_client.get());
        m_health = std::make_unique<MappingHealth>(m_client.get());
        m_files = std::make_unique<FileActions>(m_client.get(), m_health.get());
        m_downloads = std::make_unique<DownloadActions>(m_transfers.get(), m_shares.get(), m_files.get());
        m_page = std::make_unique<SearchPage>(m_friends.get(), m_lists.get(), m_downloads.get());
        m_news = m_page->findChild<QTreeView *>(u"news"_s);
        QVERIFY(m_news);
        m_page->resize(1000, 400);
        m_page->show();
        QVERIFY(QTest::qWaitForWindowExposed(m_page.get()));
    }

    void cleanup()
    {
        m_page.reset();
        m_downloads.reset();
        m_files.reset();
        m_health.reset();
        m_transfers.reset();
        m_shares.reset();
        m_lists.reset();
        m_friends.reset();
        m_client.reset();
        m_daemon.reset();
    }

    void listsNews()
    {
        start();
        QTRY_COMPARE(rows(), QStringList({u"Album (2 files)"_s, u"b-side.mp3"_s, u"3 files in Old"_s,
                                          u"New shared folder: Music (4 files)"_s}));
        QVERIFY(m_news->isVisible());
        QCOMPARE(m_news->model()->index(0, 2).data().toString(), u"Alice"_s);
        QCOMPARE(m_news->model()->index(0, 4).data().toString(), u"Music/Rock/Album"_s);
        QCOMPARE(m_asked.value("limit").toInt(), 100);

        // Expanding fetches the files, all pages of them.
        const QModelIndex album = m_news->model()->index(0, 0);
        QVERIFY(m_news->model()->hasChildren(album));
        QVERIFY(!m_news->model()->hasChildren(m_news->model()->index(1, 0)));
        m_news->expand(album);
        QTRY_COMPARE(rows(album), QStringList({u"CD1/one.flac"_s, u"two.flac"_s}));
        QVERIFY(m_news->isExpanded(album));

        // More news: the album stays open, under the same row's data.
        m_entries.prepend(entry(u"New"_s, true, 5, 400));
        m_daemon->notifyAll("filelist.changed", QJsonObject{{"friend", "F1"}});
        QTRY_COMPARE_WITH_TIMEOUT(rows().size(), 5, 10000);
        const QModelIndex moved = m_news->model()->index(1, 0);
        QCOMPARE(moved.data().toString(), u"Album (2 files)"_s);
        QTRY_COMPARE(rows(moved).size(), 2);
        QVERIFY(m_news->isExpanded(moved));
    }

    // The filters apply to the news, and the limit is a setting.
    void filtersAndLimit()
    {
        start();
        QTRY_COMPARE(rows().size(), 4);
        for (QComboBox *c : m_page->findChildren<QComboBox *>())
            c->setCurrentIndex(1); // Video, under 10 MiB, Alice
        m_page->findChild<QCheckBox *>()->setChecked(true);
        QTRY_VERIFY(m_asked.value("onlineOnly").toBool());
        QCOMPARE(m_asked.value("kinds").toArray(), QJsonArray{"video"});
        QCOMPARE(m_asked.value("maxSize").toInteger(), 10 * 1024 * 1024);
        QCOMPARE(m_asked.value("friends").toArray(), QJsonArray{"F1"});
        QVERIFY(!m_asked.contains("text"));

        AppSettings::instance()->setNewsLimit(30);
        QTRY_COMPARE(m_asked.value("limit").toInt(), 30);
        AppSettings::instance()->setNewsLimit(100);
        QTRY_COMPARE(m_asked.value("limit").toInt(), 100);

        m_entries = {};
        m_page->findChild<QCheckBox *>()->setChecked(false);
        QTRY_VERIFY(showsText(u"Nothing new with these filters"_s));
    }

    // Typing searches; clearing the text brings the news back.
    void searchReplacesNews()
    {
        start();
        QTRY_VERIFY(m_news->isVisible());
        auto *results = m_page->findChild<QTreeView *>(u"searchResults"_s);
        m_page->setQuery(u"found"_s);
        QTRY_VERIFY(results->isVisible());
        QVERIFY(!m_news->isVisible());
        m_page->setQuery({});
        QTRY_VERIFY(m_news->isVisible());
        QCOMPARE(rows().size(), 4);
    }

    // Double-click downloads a file but only opens a folder.
    void activating()
    {
        QStringList added;
        m_daemon->on("downloads.add", [&](const QJsonValue &p, bool &) {
            added << p.toObject().value("name").toString();
            return QJsonObject{{"id", 1}};
        });
        m_daemon->on("downloads.addFolder", [&](const QJsonValue &, bool &) {
            added << u"folder"_s;
            return QJsonObject();
        });
        start();
        QTRY_COMPARE(rows().size(), 4);
        Q_EMIT m_news->activated(m_news->model()->index(1, 0));
        QTRY_COMPARE(added, QStringList{u"b-side.mp3"_s});
        Q_EMIT m_news->activated(m_news->model()->index(0, 0));
        QTRY_VERIFY(m_news->isExpanded(m_news->model()->index(0, 0)));
        QCOMPARE(added.size(), 1);
    }

    void olderDaemon()
    {
        m_features = {};
        start();
        QTRY_VERIFY(showsText(u"newer version of the Relvia daemon"_s));
        QCOMPARE(m_daemon->callCount(u"news.list"_s), 0);
    }

    void nothingNew()
    {
        m_entries = {};
        start();
        QTRY_COMPARE(m_daemon->callCount(u"news.list"_s) > 0, true);
        QTRY_VERIFY(showsText(u"add from now on"_s));
        QVERIFY(!m_news->isVisible());
    }
};

QTEST_MAIN(TestSearchPage)
#include "tst_searchpage.moc"
