// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/DockEvents.h"

#include <QSignalSpy>
#include <QTest>

class TestDockEvents : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    void clickOnTheDockIcon()
    {
        DockEvents dock;
        QSignalSpy activated(&dock, &DockEvents::activated);
        QApplicationStateChangeEvent away(Qt::ApplicationInactive);
        QCoreApplication::sendEvent(qApp, &away);
        QCOMPARE(activated.count(), 0);
        for (int clicks = 1; clicks <= 2; ++clicks) {
            QApplicationStateChangeEvent click(Qt::ApplicationActive);
            QCoreApplication::sendEvent(qApp, &click);
            QCOMPARE(activated.count(), clicks);
        }
    }

    // Quitting is left to whoever listens, until they allow it.
    void quit()
    {
        DockEvents dock;
        QSignalSpy quitRequested(&dock, &DockEvents::quitRequested);
        QSignalSpy aboutToQuit(qApp, &QCoreApplication::aboutToQuit);
        QEvent first(QEvent::Quit);
        first.ignore();
        QVERIFY(QCoreApplication::sendEvent(qApp, &first));
        QVERIFY(first.isAccepted()); // or macOS reports that Relvia prevented logging out
        QCOMPARE(quitRequested.count(), 0);
        QTRY_COMPARE(quitRequested.count(), 1);

        dock.allowQuit();
        QEvent second(QEvent::Quit);
        QVERIFY(!dock.eventFilter(qApp, &second));
        QCoreApplication::processEvents();
        QCOMPARE(quitRequested.count(), 1);
    }
};

QTEST_MAIN(TestDockEvents)
#include "tst_dockevents.moc"
