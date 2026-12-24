// SPDX-License-Identifier: GPL-3.0-or-later
#include "FakeDaemon.h"
#include "client/DaemonClient.h"
#include "client/FileLists.h"
#include "client/FriendsService.h"
#include "client/MappingHealth.h"
#include "client/SharesService.h"
#include "client/TransfersService.h"
#include "views/BrowsePage.h"
#include "views/DownloadActions.h"
#include "views/FileActions.h"
#include "views/FilterHeader.h"
#include "views/UiHelpers.h"

#include <QAction>
#include <QCheckBox>
#include <QComboBox>
#include <QIconEngine>
#include <QJsonArray>
#include <QJsonObject>
#include <QLabel>
#include <QLineEdit>
#include <QPainter>
#include <QSettings>
#include <QSignalSpy>
#include <QSortFilterProxyModel>
#include <QTemporaryDir>
#include <QTest>
#include <QToolButton>
#include <QTreeView>

#include <memory>

using namespace Qt::StringLiterals;

namespace {

QJsonObject file(const QString &name, const QString &kind)
{
    return {{u"name"_s, name},
            {u"size"_s, 1000},
            {u"modTime"_s, u"2026-12-01T10:00:00Z"_s},
            {u"hash"_s, u"00ff"_s + name},
            {u"kind"_s, kind}};
}

// My Shares: one share, Music, holding a folder and three files.
QJsonValue browseReply(const QJsonValue &params)
{
    const QJsonObject p = params.toObject();
    const qint64 share = p.value(u"shareId"_s).toInteger();
    const QString path = p.value(u"path"_s).toString();
    if (share == 0)
        return QJsonObject{{u"folders"_s, QJsonArray{QJsonObject{{u"shareId"_s, 1},
                                                                 {u"name"_s, u"Music"_s},
                                                                 {u"files"_s, 4},
                                                                 {u"bytes"_s, 4000},
                                                                 {u"hasFolders"_s, true}}}}};
    QJsonObject l{{u"shareId"_s, 1}, {u"shareName"_s, u"Music"_s}, {u"path"_s, path}};
    if (path.isEmpty()) {
        l.insert(u"folders"_s, QJsonArray{QJsonObject{{u"shareId"_s, 1},
                                                      {u"name"_s, u"Albums"_s},
                                                      {u"files"_s, 1},
                                                      {u"bytes"_s, 1000},
                                                      {u"hasFolders"_s, false}}});
        l.insert(u"files"_s, QJsonArray{file(u"Track 01.mp3"_s, u"audio"_s), file(u"Track 02.mp3"_s, u"audio"_s),
                                        file(u"notes.txt"_s, u"document"_s)});
    } else {
        l.insert(u"files"_s, QJsonArray{file(u"Live.flac"_s, u"audio"_s)});
    }
    return l;
}

// The same with onlyCopies: the folder, and one of the files.
QJsonValue onlyReply(const QJsonValue &params)
{
    const QJsonObject p = params.toObject();
    if (p.value(u"shareId"_s).toInteger() != 0 && p.value(u"path"_s).toString().isEmpty())
        return QJsonObject{{u"shareId"_s, 1},
                           {u"shareName"_s, u"Music"_s},
                           {u"folders"_s, QJsonArray{QJsonObject{{u"shareId"_s, 1},
                                                                 {u"name"_s, u"Albums"_s},
                                                                 {u"files"_s, 1},
                                                                 {u"bytes"_s, 1000}}}},
                           {u"files"_s, QJsonArray{file(u"Track 02.mp3"_s, u"audio"_s)}}};
    QJsonObject l = browseReply(params).toObject();
    if (p.value(u"shareId"_s).toInteger() == 0) {
        QJsonObject music = l.value(u"folders"_s).toArray().first().toObject();
        music.insert(u"files"_s, 2);
        music.insert(u"bytes"_s, 2048);
        l.insert(u"folders"_s, QJsonArray{music});
    }
    return l;
}

QStringList names(const QTreeView *view)
{
    QStringList out;
    for (int row = 0; row < view->model()->rowCount(); ++row)
        out << view->model()->index(row, 0).data().toString();
    return out;
}

// Answers like Windows' file icons at 100% scale: exact sizes up to 48 px,
// and 256 px for anything larger.
class JumboIconEngine : public QIconEngine
{
public:
    void paint(QPainter *painter, const QRect &rect, QIcon::Mode, QIcon::State) override
    {
        painter->fillRect(rect, Qt::red);
    }
    QIconEngine *clone() const override { return new JumboIconEngine; }
    QPixmap scaledPixmap(const QSize &size, QIcon::Mode, QIcon::State, qreal) override
    {
        QPixmap pm(size.width() > 48 ? QSize(256, 256) : size);
        pm.fill(Qt::red);
        return pm;
    }
    QPixmap pixmap(const QSize &size, QIcon::Mode mode, QIcon::State state) override
    {
        return scaledPixmap(size, mode, state, 1.0);
    }
};

} // namespace

class TestBrowsePage : public QObject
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
    std::unique_ptr<BrowsePage> m_page;
    QTreeView *m_view = nullptr;
    FilterHeader *m_header = nullptr;
    QCheckBox *m_only = nullptr;
    QJsonArray m_features;

    const QStringList m_all{u"Albums"_s, u"notes.txt"_s, u"Track 01.mp3"_s, u"Track 02.mp3"_s};

    // Whether a label of the page (not in the list) shows this text.
    bool shows(const QString &text) const
    {
        for (const QLabel *l : m_page->findChildren<QLabel *>())
            if (l->isVisible() && l->text().contains(text))
                return true;
        return false;
    }

    QLabel *noMatchesLabel() const
    {
        for (QLabel *l : m_view->viewport()->findChildren<QLabel *>())
            if (l->isVisible())
                return l;
        return nullptr;
    }

    QPoint buttonCenter() const { return m_header->buttonRect().center(); }

private Q_SLOTS:
    void initTestCase()
    {
        // The page keeps its layout in QSettings: not in the real ones.
        QVERIFY(m_settingsDir.isValid());
        QSettings::setDefaultFormat(QSettings::IniFormat);
        QSettings::setPath(QSettings::IniFormat, QSettings::UserScope, m_settingsDir.path());
    }

    // The platform's file icons are drawn by the system on every paint
    // (on Windows, from images up to 256 px), which made resizing a long
    // list lag: rows get plain pixmaps of row-icon sizes instead.
    void fileIconsArePlainPixmaps()
    {
        for (const QIcon &icon : {Ui::fileIcon(u"film.mkv"_s), Ui::folderIcon()}) {
            QVERIFY(!icon.isNull());
            const QList<QSize> sizes = icon.availableSizes();
            QVERIFY(!sizes.isEmpty());
            for (const QSize &s : sizes)
                QVERIFY2(s.width() <= 128, qPrintable(u"%1 px"_s.arg(s.width())));
            QVERIFY(!icon.pixmap(16, 16).isNull());
        }
    }

    // What Windows answers depends on the screen's scale: at 100%, anything
    // above 48 px comes as a 256 px image.
    void oversizedIconsAreScaledDown()
    {
        const QIcon icon = Ui::plainIcon(QIcon(new JumboIconEngine));
        const QList<QSize> sizes = icon.availableSizes();
        QVERIFY(sizes.contains(QSize(48, 48)));
        QVERIFY(sizes.contains(QSize(64, 64)));
        QVERIFY(!sizes.contains(QSize(256, 256)));
    }

    void init()
    {
        m_features = {"shares.browse", "onlyCopies"};
        m_daemon = std::make_unique<FakeDaemon>();
        m_daemon->on("daemon.status", [this](const QJsonValue &, bool &) {
            return QJsonObject{{"version", "9.9.9"},   {"apiVersion", 1},          {"pid", 1},
                               {"hostname", "nas"},    {"os", "linux"},            {"arch", "amd64"},
                               {"startedAt", "2026-12-17T10:00:00Z"},              {"uptimeSeconds", 5},
                               {"dataDir", "/config"}, {"pathSeparator", "/"},
                               {"features", m_features}};
        });
        m_daemon->on("daemon.subscribe", [](const QJsonValue &, bool &) { return QJsonValue(true); });
        m_daemon->on("identity.get", [](const QJsonValue &, bool &) { return QJsonObject{{"name", "Me"}}; });
        m_daemon->on("friends.list", [](const QJsonValue &, bool &) { return QJsonArray(); });
        m_daemon->on("friends.requests", [](const QJsonValue &, bool &) { return QJsonArray(); });
        m_daemon->on("friends.getSettings", [](const QJsonValue &, bool &) { return QJsonObject(); });
        m_daemon->on("shares.list", [](const QJsonValue &, bool &) { return QJsonArray(); });
        m_daemon->on("shares.browse", [](const QJsonValue &params, bool &) {
            return params.toObject().value(u"onlyCopies"_s).toBool() ? onlyReply(params) : browseReply(params);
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
        m_page = std::make_unique<BrowsePage>(m_friends.get(), m_lists.get(), m_shares.get(), m_downloads.get());
        m_view = m_page->findChild<QTreeView *>(u"browseFiles"_s);
        QVERIFY(m_view);
        m_header = qobject_cast<FilterHeader *>(m_view->header());
        QVERIFY(m_header);
        m_only = m_page->findChild<QCheckBox *>();
        QVERIFY(m_only);
        m_page->resize(900, 500);
        m_page->show();
        QVERIFY(QTest::qWaitForWindowExposed(m_page.get()));

        m_client->start();
        // With no friends the page opens My Shares, once everything has
        // loaded (until then it may start over at the top).
        QVERIFY(QTest::qWaitFor([&] { return m_friends->isLoaded() && m_lists->canBrowseOwn(); }, 10000));
        auto *friendCombo = m_page->findChild<QComboBox *>();
        QVERIFY(friendCombo);
        QCOMPARE(friendCombo->currentData().toString(), BrowsePage::OwnId);
        QTRY_COMPARE(names(m_view), QStringList({u"Music"_s}));
        m_page->showLocation(BrowsePage::OwnId, 1, {});
        QTRY_COMPARE(names(m_view), QStringList({u"Albums"_s, u"notes.txt"_s, u"Track 01.mp3"_s, u"Track 02.mp3"_s}));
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

    // The header looks and behaves as a tree view's own: labels on the
    // left, columns that can be dragged into another order.
    void headerKeepsTreeViewDefaults()
    {
        QCOMPARE(m_header->defaultAlignment(), Qt::AlignLeft | Qt::AlignVCenter);
        QVERIFY(m_header->sectionsMovable());
    }

    // Sizes change while a share is indexed: rows sorted by size stay where
    // they are, until there's a new file.
    void refreshKeepsRowsInPlace()
    {
        QJsonArray files;
        const auto set = [&files](const QList<std::pair<QString, int>> &list) {
            files = {};
            for (const auto &[name, size] : list) {
                QJsonObject f = file(name, u"audio"_s);
                f["size"] = size;
                files.append(f);
            }
        };
        m_daemon->on("shares.browse", [&](const QJsonValue &params, bool &) {
            QJsonValue v = browseReply(params);
            QJsonObject o = v.toObject();
            if (o.contains("files"))
                o["files"] = files;
            return QJsonValue(o);
        });
        const auto refresh = [this] { m_daemon->notifyAll(u"share.listChanged"_s, QJsonObject()); };
        const auto sizeOf = [this](const QString &name) {
            const auto found = m_view->model()->match(m_view->model()->index(0, 0), Qt::DisplayRole, name);
            return found.isEmpty() ? QString() : found.first().siblingAtColumn(1).data(Qt::ToolTipRole).toString();
        };
        set({{u"a"_s, 1}, {u"b"_s, 2}, {u"c"_s, 3}});
        m_view->sortByColumn(1, Qt::AscendingOrder);
        refresh();
        QTRY_VERIFY(names(m_view).contains(u"c"_s));
        QStringList shown = names(m_view);
        shown.removeAll(u"Albums"_s);
        QCOMPARE(shown, (QStringList{u"a"_s, u"b"_s, u"c"_s}));
        const QStringList before = names(m_view);
        m_view->setCurrentIndex(m_view->model()->match(m_view->model()->index(0, 0), Qt::DisplayRole, u"b"_s).first());

        set({{u"a"_s, 9}, {u"b"_s, 8}, {u"c"_s, 7}});
        refresh();
        QTRY_VERIFY(sizeOf(u"a"_s).startsWith(u'9'));
        QCOMPARE(names(m_view), before);
        QCOMPARE(m_view->currentIndex().siblingAtColumn(0).data().toString(), u"b"_s);

        set({{u"a"_s, 9}, {u"b"_s, 8}, {u"c"_s, 7}, {u"d"_s, 6}});
        refresh();
        QTRY_VERIFY(names(m_view).contains(u"d"_s));
        shown = names(m_view);
        shown.removeAll(u"Albums"_s);
        QCOMPARE(shown, (QStringList{u"d"_s, u"c"_s, u"b"_s, u"a"_s}));

        // Rows a filter hid come back to their place.
        const QStringList all = names(m_view);
        m_header->setFilterText(u"b"_s);
        QVERIFY(m_view->model()->rowCount() < all.size());
        m_header->setFilterText({});
        QCOMPARE(names(m_view), all);
    }

    // Files and folders both, ignoring case.
    void filtersFilesAndFolders()
    {
        QSignalSpy changed(m_header, &FilterHeader::filterChanged);
        m_header->setFilterText(u"track"_s);
        QCOMPARE(names(m_view), QStringList({u"Track 01.mp3"_s, u"Track 02.mp3"_s}));
        m_header->setFilterText(u"ALB"_s);
        QCOMPARE(names(m_view), QStringList({u"Albums"_s}));
        m_header->setFilterText(u"ALB"_s);
        QCOMPARE(changed.size(), 2);
        m_header->setFilterText({});
        QCOMPARE(m_view->model()->rowCount(), 4);
    }

    // The button opens the filter instead of sorting by name; the rest of
    // the section still sorts.
    void buttonOpensFilterWithoutSorting()
    {
        QVERIFY(!m_header->buttonRect().isEmpty());
        QSignalSpy clicked(m_header, &QHeaderView::sectionClicked);
        QCOMPARE(m_header->sortIndicatorOrder(), Qt::AscendingOrder);

        QTest::mouseClick(m_header->viewport(), Qt::LeftButton, {}, buttonCenter());
        QCOMPARE(clicked.size(), 0);
        QCOMPARE(m_header->sortIndicatorOrder(), Qt::AscendingOrder);
        auto *edit = m_header->findChild<QLineEdit *>();
        QVERIFY(edit);
        QVERIFY(edit->isVisible());

        QTest::keyClicks(edit, u"notes"_s);
        QCOMPARE(m_header->filterText(), u"notes"_s);
        QCOMPARE(names(m_view), QStringList({u"notes.txt"_s}));
        // Escape closes the popup and keeps the filter.
        QTest::keyClick(edit, Qt::Key_Escape);
        QTRY_VERIFY(!edit->isVisible());
        QCOMPARE(m_header->filterText(), u"notes"_s);

        // Left of the button, the section sorts as before.
        QTest::mouseClick(m_header->viewport(), Qt::LeftButton, {},
                          QPoint(m_header->sectionViewportPosition(0) + 20, buttonCenter().y()));
        QCOMPARE(clicked.size(), 1);
        QCOMPARE(m_header->sortIndicatorOrder(), Qt::DescendingOrder);
    }

    void shortcutOpensFilter()
    {
        QAction *find = nullptr;
        for (QAction *a : m_page->actions())
            if (a->shortcut() == QKeySequence(Qt::CTRL | Qt::SHIFT | Qt::Key_F))
                find = a;
        QVERIFY(find);
        // Not Ctrl+F: that's the main window's Find Files.
        QCOMPARE(find->shortcutContext(), Qt::WindowShortcut);
        find->trigger();
        auto *edit = m_header->findChild<QLineEdit *>();
        QVERIFY(edit);
        QVERIFY(edit->isVisible());
        edit->parentWidget()->close();
    }

    void rightClickClearsFilter()
    {
        m_header->setFilterText(u"track"_s);
        QSignalSpy clicked(m_header, &QHeaderView::sectionClicked);
        QTest::mouseClick(m_header->viewport(), Qt::RightButton, {}, buttonCenter());
        QCOMPARE(m_header->filterText(), QString());
        QCOMPARE(m_view->model()->rowCount(), 4);
        QCOMPARE(clicked.size(), 0);
    }

    // The list stays (with the header and its button) and says why it's
    // empty, with a link that clears the filter.
    void noMatchesSaysSo()
    {
        QVERIFY(!noMatchesLabel());
        m_header->setFilterText(u"zzz"_s);
        QCOMPARE(m_view->model()->rowCount(), 0);
        QVERIFY(m_view->isVisible());
        QLabel *label = noMatchesLabel();
        QVERIFY(label);
        QVERIFY2(label->text().contains(u"No matches for “zzz”"_s), qPrintable(label->text()));
        Q_EMIT label->linkActivated(u"clear"_s);
        QCOMPARE(m_header->filterText(), QString());
        QCOMPARE(m_view->model()->rowCount(), 4);
        QVERIFY(!noMatchesLabel());
    }

    // A filter is for one folder: opening another clears it.
    void folderChangeClearsFilter()
    {
        m_header->setFilterText(u"alb"_s);
        QCOMPARE(names(m_view), QStringList({u"Albums"_s}));
        Q_EMIT m_view->activated(m_view->model()->index(0, 0));
        QTRY_COMPARE(names(m_view), QStringList({u"Live.flac"_s}));
        QCOMPARE(m_header->filterText(), QString());
    }

    // Only copies shows less of the same folder, with what that means, and
    // works together with the name filter.
    void onlyCopies()
    {
        QVERIFY(m_only->isVisible());
        QVERIFY(!m_only->isChecked());
        m_header->setFilterText(u"track"_s);
        m_only->click();
        QTRY_COMPARE(names(m_view), QStringList({u"Track 02.mp3"_s}));
        QCOMPARE(m_header->filterText(), u"track"_s);
        m_header->setFilterText({});
        QCOMPARE(names(m_view), QStringList({u"Albums"_s, u"Track 02.mp3"_s}));
        QVERIFY(shows(u"Files no friend shares a copy of with you"_s));
        QTRY_VERIFY(shows(u"2 files, 2.0 KiB"_s)); 

        Q_EMIT m_view->activated(m_view->model()->index(0, 0));
        QTRY_COMPARE(names(m_view), QStringList({u"Live.flac"_s}));
        m_page->findChild<QToolButton *>()->click();
        QTRY_COMPARE(names(m_view), QStringList({u"Albums"_s, u"Track 02.mp3"_s}));

        m_only->click();
        QTRY_COMPARE(names(m_view), m_all);
        QVERIFY(shows(u"Everything you share"_s));
    }

    // The daemon may need a while to find them: it's asked again until it's
    // done, and the page says what it's doing.
    void onlyCopiesTakeTime()
    {
        bool ready = false;
        m_daemon->on("shares.browse", [&](const QJsonValue &params, bool &) -> QJsonValue {
            if (!params.toObject().value(u"onlyCopies"_s).toBool())
                return browseReply(params);
            if (ready)
                return onlyReply(params);
            return QJsonObject{{"__error", QJsonObject{{"code", -32012}, {"message", "not yet"}}}};
        });
        m_only->click();
        QTRY_VERIFY(shows(u"Calculating…"_s));
        ready = true;
        QTRY_COMPARE(names(m_view), QStringList({u"Albums"_s, u"Track 02.mp3"_s}));
        QTRY_VERIFY(m_view->isVisible());
        QTest::qWait(600); // nothing late replaces the list
        QVERIFY(m_view->isVisible());
    }

    void noOnlyCopies()
    {
        m_daemon->on("shares.browse", [](const QJsonValue &params, bool &) -> QJsonValue {
            if (params.toObject().value(u"onlyCopies"_s).toBool())
                return QJsonObject{{"shareId", params.toObject().value(u"shareId"_s)}, {"shareName", "Music"}};
            return browseReply(params);
        });
        m_only->click();
        QTRY_VERIFY(shows(u"No files with only one copy"_s));
        QVERIFY(shows(u"a friend shares a copy of every file here"_s));
    }

    // Going to a file shows it, whoever has copies; the link in Statistics
    // turns the filter on.
    void onlyCopiesFromElsewhere()
    {
        m_page->showOnlyCopies();
        QVERIFY(m_only->isChecked());
        QTRY_VERIFY(shows(u"2 files, 2.0 KiB"_s));
        QTRY_COMPARE(names(m_view), QStringList({u"Music"_s}));
        m_page->showLocation(BrowsePage::OwnId, 1, {}, u"notes.txt"_s);
        QVERIFY(!m_only->isChecked());
        QTRY_COMPARE(names(m_view), m_all);
        QTRY_COMPARE(m_view->currentIndex().siblingAtColumn(0).data().toString(), u"notes.txt"_s);
    }

    // A file's copies are everyone's business: any friend's list counts.
    void onlyCopiesFollowEveryList()
    {
        m_only->click();
        QTRY_COMPARE(names(m_view), QStringList({u"Albums"_s, u"Track 02.mp3"_s}));
        m_daemon->on("shares.browse", [](const QJsonValue &params, bool &) -> QJsonValue {
            QJsonObject l = onlyReply(params).toObject();
            l.remove(u"files"_s);
            return l;
        });
        Q_EMIT m_lists->listChanged(u"someone"_s);
        QTRY_COMPARE(names(m_view), QStringList({u"Albums"_s}));
    }

    // Downloading a folder then means what's shown of it.
    void onlyCopiesDownload()
    {
        QList<QJsonObject> asked;
        m_daemon->on("downloads.addFolder", [&](const QJsonValue &params, bool &reply) {
            asked << params.toObject();
            reply = false;
            return QJsonValue();
        });
        m_downloads->downloadFolder(u"bob"_s, 1, u"Albums"_s, m_page.get());
        m_downloads->downloadFolder(u"bob"_s, 1, u"Albums"_s, m_page.get(), {}, true);
        QTRY_COMPARE(asked.size(), 2);
        QVERIFY(!asked.at(0).contains(u"onlyCopies"_s));
        QCOMPARE(asked.at(1).value(u"onlyCopies"_s), QJsonValue(true));
    }

    // An older daemon would ignore the filter and list everything.
    void olderDaemonHasNoOnlyCopies()
    {
        m_only->click();
        QTRY_COMPARE(names(m_view), QStringList({u"Albums"_s, u"Track 02.mp3"_s}));
        m_client->disconnectFromDaemon();
        m_features = {"shares.browse"};
        m_client->reconnectNow();
        QTRY_VERIFY(!m_only->isVisible());
        QTRY_COMPARE(names(m_view), QStringList({u"Music"_s}));
        QTRY_VERIFY(shows(u"4 files"_s));
    }
};

QTEST_MAIN(TestBrowsePage)
#include "tst_browsepage.moc"
