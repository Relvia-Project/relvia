// SPDX-License-Identifier: GPL-3.0-or-later
// Grabs the website's screenshots from the real main window, connected to the
// daemons screenshots.sh set up. The window is never shown on screen: it is
// rendered into images at twice its size, whatever the display's scaling.
//
//   relvia-capture --endpoint E --out DIR --scheme light|dark [--host NAME]
//
// Writes DIR/search-SCHEME.png, transfers-SCHEME.png and myshares-SCHEME.png.
// Exits non-zero when something it waits for doesn't appear.
#include "client/ConnectionProfile.h"
#include "client/DaemonClient.h"
#include "views/AppStyle.h"
#include "views/BrowsePage.h"
#include "views/MainWindow.h"
#include "views/SearchPage.h"
#include "views/TransfersPage.h"

#include <QAbstractItemModel>
#include <QApplication>
#include <QCommandLineParser>
#include <QComboBox>
#include <QDialog>
#include <QDir>
#include <QImage>
#include <QLabel>
#include <QLineEdit>
#include <QSettings>
#include <QSplitter>
#include <QStatusBar>
#include <QStyleHints>
#include <QTabWidget>
#include <QTemporaryDir>
#include <QTest>
#include <QTreeView>

#include <cstdio>
#include <functional>
#include <cstdlib>

using namespace Qt::StringLiterals;

namespace {

constexpr qreal Scale = 2;
constexpr int Timeout = 30000;

MainWindow *win;
QString outDir, scheme, host;

[[noreturn]] void fail(const char *what)
{
    std::fprintf(stderr, "relvia-capture: %s\n", what);
    std::exit(1);
}

void waitFor(const std::function<bool()> &cond, const char *what, int timeout = Timeout)
{
    if (!QTest::qWaitFor(cond, timeout))
        fail(what);
}

int column(const QTreeView *v, const QString &header)
{
    for (int c = 0; c < v->model()->columnCount(); ++c)
        if (v->model()->headerData(c, Qt::Horizontal).toString() == header)
            return c;
    return -1;
}

// The tree view in page that has a column with this header.
QTreeView *viewWith(QWidget *page, const QString &header)
{
    for (QTreeView *v : page->findChildren<QTreeView *>())
        if (v->model() && column(v, header) >= 0)
            return v;
    return nullptr;
}

bool selectRow(QTreeView *v, const QString &name)
{
    QAbstractItemModel *m = v->model();
    for (int r = 0; r < m->rowCount(); ++r) {
        const QModelIndex i = m->index(r, 0);
        if (i.data().toString() == name) {
            v->setCurrentIndex(i);
            v->selectionModel()->select(i, QItemSelectionModel::ClearAndSelect | QItemSelectionModel::Rows);
            return true;
        }
    }
    return false;
}

QComboBox *comboWith(QWidget *page, const QString &text)
{
    for (QComboBox *c : page->findChildren<QComboBox *>())
        if (c->findText(text) >= 0)
            return c;
    return nullptr;
}

void choose(QComboBox *c, const QString &text)
{
    const int i = c->findText(text);
    c->setCurrentIndex(i);
    Q_EMIT c->activated(i);
}

// ready, if given, must hold when the window is rendered.
void shot(const QString &name, QSize size, const std::function<bool()> &ready = {})
{
    win->resize(size);
    QTest::qWait(1000);
    for (QWidget *w : QApplication::topLevelWidgets())
        if (w != win && w->isVisible() && qobject_cast<QDialog *>(w))
            w->close();
    // The status bar names the daemon's computer: not this one's.
    for (QLabel *l : win->statusBar()->findChildren<QLabel *>()) {
        const QString t = l->text();
        const qsizetype on = t.lastIndexOf(" on "_L1);
        if (t.startsWith("Connected to daemon"_L1) && on > 0)
            l->setText(t.left(on + 4) + host);
    }
    if (ready)
        waitFor(ready, "what the page shows didn't settle", 3 * 60 * 1000);
    QImage img(size * Scale, QImage::Format_ARGB32_Premultiplied);
    img.setDevicePixelRatio(Scale);
    img.fill(Qt::transparent);
    win->render(&img);
    const QString path = QDir(outDir).filePath(name + u'-' + scheme + ".png"_L1);
    if (!img.save(path))
        fail("can't write an image");
    std::printf("%s\n", qPrintable(QDir::toNativeSeparators(path)));
}

} // namespace

int main(int argc, char *argv[])
{
    QApplication app(argc, argv);
    QApplication::setApplicationName(u"Relvia"_s);
    QApplication::setOrganizationName(u"RelviaCapture"_s);

    QCommandLineParser parser;
    const QCommandLineOption endpointOpt(u"endpoint"_s, u"Alex's control endpoint."_s, u"endpoint"_s);
    const QCommandLineOption outOpt(u"out"_s, u"Folder for the images."_s, u"dir"_s);
    const QCommandLineOption schemeOpt(u"scheme"_s, u"light or dark."_s, u"scheme"_s, u"light"_s);
    const QCommandLineOption hostOpt(u"host"_s, u"Computer name for the status bar."_s, u"name"_s, u"alex-pc"_s);
    parser.addOptions({endpointOpt, outOpt, schemeOpt, hostOpt});
    parser.process(app);
    if (!parser.isSet(endpointOpt) || !parser.isSet(outOpt))
        fail("--endpoint and --out are required");
    outDir = parser.value(outOpt);
    scheme = parser.value(schemeOpt);
    host = parser.value(hostOpt);
    QDir().mkpath(outDir);

    // Settings go to a temporary folder, never the user's.
    QTemporaryDir settings;
    QSettings::setDefaultFormat(QSettings::IniFormat);
    QSettings::setPath(QSettings::IniFormat, QSettings::UserScope, settings.path());
    QGuiApplication::styleHints()->setColorScheme(scheme == "dark"_L1 ? Qt::ColorScheme::Dark
                                                                      : Qt::ColorScheme::Light);
    AppStyle::install();

    DaemonClient client;
    ProfileStore store;
    ConnectionProfile profile = ConnectionProfile::makeLocal(parser.value(endpointOpt));
    profile.id = u"capture"_s;
    profile.name = u"This Computer"_s;
    client.setProfile(profile);
    MainWindow w(&client, &store);
    win = &w;
    w.setAttribute(Qt::WA_DontShowOnScreen);
    w.resize(1040, 620);
    w.show();
    client.start();
    waitFor([&] { return client.state() == DaemonClient::State::Connected; }, "not connected to the daemon");

    auto *search = w.findChild<SearchPage *>();
    auto *transfers = w.findChild<TransfersPage *>();
    auto *browse = w.findChild<BrowsePage *>();
    QTabWidget *tabs = nullptr;
    for (QTabWidget *t : w.findChildren<QTabWidget *>())
        if (t->indexOf(search) >= 0)
            tabs = t;
    if (!search || !transfers || !browse || !tabs)
        fail("the main window's pages weren't found");

    // Search: results for "lisbon", the file three friends have selected.
    tabs->setCurrentWidget(search);
    search->findChild<QLineEdit *>()->setText(u"lisbon"_s);
    QTreeView *results = viewWith(search, u"Sources"_s);
    waitFor([&] { return results->model()->rowCount() >= 50; }, "no search results");
    QTest::qWait(500);
    if (!selectRow(results, u"Lisbon drone footage.mp4"_s))
        fail("the drone footage isn't in the search results");
    shot(u"search"_s, QSize(1040, 620));

    // Transfers: the download from three friends selected, its sources below.
    tabs->setCurrentWidget(transfers);
    QTreeView *downloads = viewWith(transfers, u"Progress"_s);
    waitFor([&] { return downloads->model()->rowCount() == 5; }, "the downloads aren't listed");
    downloads->setColumnHidden(column(downloads, u"Saved to"_s), true);
    if (!selectRow(downloads, u"Lisbon drone footage.mp4"_s))
        fail("the drone footage isn't downloading");
    QTreeView *sources = viewWith(transfers, u"Damaged"_s);
    waitFor([&] { return sources && sources->model()->rowCount() == 3; }, "the download's three sources aren't shown");
    for (QSplitter *s : transfers->findChildren<QSplitter *>())
        if (s->orientation() == Qt::Vertical)
            s->setSizes({250, 215});
    // The script waits for steady speeds by the daemon's numbers, but the
    // GUI reads them a little later, and they swing: wait until what it
    // shows has a speed and under an hour left for every download.
    const int statusCol = column(downloads, u"Status"_s), speedCol = column(downloads, u"Speed"_s),
              etaCol = column(downloads, u"Time left"_s);
    if (statusCol < 0 || speedCol < 0 || etaCol < 0)
        fail("the Status, Speed or Time left column isn't in Transfers");
    const auto steady = [&] {
        const QAbstractItemModel *m = downloads->model();
        for (int r = 0; r < m->rowCount(); ++r) {
            if (m->index(r, statusCol).data().toString() != "Downloading"_L1)
                continue;
            const QString speed = m->index(r, speedCol).data().toString();
            if (!speed.endsWith("/s"_L1) || speed.startsWith("0 "_L1)
                || m->index(r, etaCol).data().toString().contains(" h "_L1))
                return false;
        }
        return true;
    };
    shot(u"transfers"_s, QSize(1040, 580), steady);

    // Browse ▸ My Shares, as Sam gets them: no Family folder.
    tabs->setCurrentWidget(browse);
    QComboBox *friendCombo = nullptr;
    waitFor([&] { return (friendCombo = comboWith(browse, u"My Shares"_s)); }, "no My Shares in Browse");
    choose(friendCombo, u"My Shares"_s);
    QComboBox *viewer = nullptr;
    waitFor([&] { return (viewer = comboWith(browse, u"What Sam sees"_s)); }, "no “What Sam sees” in Browse");
    choose(viewer, u"What Sam sees"_s);
    QTreeView *contents = viewWith(browse, u"Modified"_s);
    waitFor([&] { return contents->model()->rowCount() == 2; }, "Sam's view of My Shares isn't two folders");
    for (QTreeView *v : browse->findChildren<QTreeView *>())
        if (v != contents)
            v->expandAll();
    shot(u"myshares"_s, QSize(1040, 480));
    return 0;
}
