// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/ConnectionProfile.h"
#include "views/ChoiceButton.h"
#include "views/FirstRun.h"
#include "views/WelcomeDialog.h"

#include <QApplication>
#include <QCommandLinkButton>
#include <QSettings>
#include <QTemporaryDir>
#include <QTest>
#include <QTimer>

#include <functional>
#include <memory>

class TestFirstRun : public QObject
{
    Q_OBJECT

    // Watches for the welcome dialog that ensureProfile opens and hands it
    // to act; m_seen says whether one appeared. Stopped after each test.
    void onWelcome(std::function<void(WelcomeDialog *)> act)
    {
        m_seen = false;
        m_watch = std::make_unique<QTimer>();
        m_watch->setInterval(10);
        connect(m_watch.get(), &QTimer::timeout, this, [this, act] {
            for (QWidget *w : QApplication::topLevelWidgets()) {
                auto *welcome = qobject_cast<WelcomeDialog *>(w);
                if (welcome && welcome->isVisible()) {
                    m_seen = true;
                    m_watch->stop();
                    act(welcome);
                    return;
                }
            }
        });
        m_watch->start();
    }

    std::unique_ptr<QTimer> m_watch;
    bool m_seen = false;

    static QCommandLinkButton *button(WelcomeDialog *dlg, const QString &text)
    {
        for (auto *b : dlg->findChildren<QCommandLinkButton *>()) {
            if (b->text() == text)
                return b;
        }
        return nullptr;
    }

private Q_SLOTS:
    void cleanup() { m_watch.reset(); }

    // With a daemon installed beside the app (the AppImage, the Windows
    // installer), the first run used to pick the local daemon and start it
    // without asking, so someone who only wanted to control a NAS got a
    // daemon here too. The user chooses.
    void asksEvenWithLocalDaemon()
    {
        QTemporaryDir dir;
        QSettings settings(dir.filePath(QStringLiteral("t.ini")), QSettings::IniFormat);
        ProfileStore store(&settings);
        store.load();

        bool bothOffered = false;
        onWelcome([&](WelcomeDialog *dlg) {
            QCommandLinkButton *local = button(dlg, QStringLiteral("Run Relvia on this computer"));
            QCommandLinkButton *remote =
                button(dlg, QStringLiteral("Connect to a daemon on another computer"));
            bothOffered = local && remote && local->isVisible() && remote->isVisible();
            if (local)
                local->click();
            else
                dlg->reject();
        });
        QVERIFY(FirstRun::ensureProfile(store, true));
        QVERIFY(m_seen);
        QVERIFY(bothOffered);
        QCOMPARE(store.profiles().size(), 1);
        QVERIFY(store.hasLocal());
    }

    void quitLeavesStoreEmpty()
    {
        QTemporaryDir dir;
        QSettings settings(dir.filePath(QStringLiteral("t.ini")), QSettings::IniFormat);
        ProfileStore store(&settings);
        store.load();

        bool localHidden = false;
        onWelcome([&](WelcomeDialog *dlg) {
            QCommandLinkButton *local = button(dlg, QStringLiteral("Run Relvia on this computer"));
            localHidden = local && !local->isVisible();
            dlg->reject();
        });
        QVERIFY(!FirstRun::ensureProfile(store, false));
        QVERIFY(m_seen);
        QVERIFY(localHidden);
        QVERIFY(store.isEmpty());
    }

    // Qt's own command link button draws its text at 9 points whatever its
    // font is: tiny on macOS. This one follows its font, and has room for it.
    void choiceButtonFollowsItsFont()
    {
        ChoiceButton b(QStringLiteral("Title"), QStringLiteral("A description of some length"));
        QFont font = b.font();
        font.setPointSizeF(13);
        b.setFont(font);
        const QSize small = b.sizeHint();
        QVERIFY(b.heightForWidth(100) > b.heightForWidth(1000)); // it wraps
        font.setPointSizeF(39);
        b.setFont(font);
        QVERIFY(b.sizeHint().height() > small.height() * 3 / 2);
        QVERIFY(b.heightForWidth(1000) >= QFontMetrics(font).height());
    }

    void welcomeUsesChoiceButtonsOnMac()
    {
#ifndef Q_OS_MACOS
        QSKIP("macOS only");
#else
        WelcomeDialog dlg(true);
        QCOMPARE(dlg.findChildren<ChoiceButton *>().size(), 2);
#endif
    }

    void skippedWithAConnection()
    {
        QTemporaryDir dir;
        QSettings settings(dir.filePath(QStringLiteral("t.ini")), QSettings::IniFormat);
        ProfileStore store(&settings);
        store.load();
        store.upsert(ConnectionProfile::makeLocal());
        QVERIFY(FirstRun::ensureProfile(store, true));
        QCOMPARE(store.profiles().size(), 1);
    }
};

QTEST_MAIN(TestFirstRun)
#include "tst_firstrun.moc"
