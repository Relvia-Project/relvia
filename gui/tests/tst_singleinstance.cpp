// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/SingleInstance.h"

#include <QDeadlineTimer>
#include <QElapsedTimer>
#include <QLockFile>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>
#include <QThread>
#include <QUuid>

#include <atomic>
#include <memory>

using namespace Qt::StringLiterals;

class TestSingleInstance : public QObject
{
    Q_OBJECT

private:
    QTemporaryDir m_dir;

    // A name no other test run uses.
    QString uniqueName() const
    {
        const QString id = QUuid::createUuid().toString(QUuid::Id128).left(12);
#ifdef Q_OS_WIN
        return u"relvia-test-"_s + id;
#else
        return m_dir.filePath(id);
#endif
    }

    // Runs a second launch's start() on another thread, as the primary
    // answers on this one.
    static SingleInstance::Role startElsewhere(const QString &name, const QStringList &args,
                                               int timeoutMs = 5000)
    {
        std::atomic<int> role = -1;
        std::unique_ptr<QThread> t(QThread::create([&] {
            SingleInstance second(name);
            role = int(second.start(args, timeoutMs));
        }));
        t->start();
        // Not QTRY_*: those return from a void function.
        QDeadlineTimer deadline(timeoutMs + 5000);
        while (!t->isFinished() && !deadline.hasExpired())
            QTest::qWait(10);
        if (!t->wait(deadline))
            qFatal("second launch never returned");
        return SingleInstance::Role(role.load());
    }

private Q_SLOTS:
    void defaultName()
    {
        const QString name = SingleInstance::defaultName();
        QVERIFY(!name.isEmpty());
        QCOMPARE(SingleInstance::defaultName(), name);
    }

    void secondLaunchForwards()
    {
        const QString name = uniqueName();
        SingleInstance primary(name);
        QCOMPARE(primary.start({}), SingleInstance::Role::Primary);
        QSignalSpy spy(&primary, &SingleInstance::activated);

        const QStringList args{u"--minimized"_s, u"a \"quoted\" path\\with ünïcode"_s};
        QCOMPARE(startElsewhere(name, args), SingleInstance::Role::Forwarded);
        QTRY_COMPARE(spy.size(), 1);
        QCOMPARE(spy.at(0).at(0).toStringList(), args);

        // And again: the server keeps listening.
        QCOMPARE(startElsewhere(name, {}), SingleInstance::Role::Forwarded);
        QTRY_COMPARE(spy.size(), 2);
        QCOMPARE(spy.at(1).at(0).toStringList(), QStringList{});
    }

    void nextLaunchAfterQuitIsPrimary()
    {
        const QString name = uniqueName();
        {
            SingleInstance first(name);
            QCOMPARE(first.start({}), SingleInstance::Role::Primary);
        }
        SingleInstance next(name);
        QCOMPARE(next.start({}), SingleInstance::Role::Primary);
    }

    // Someone holds the lock but never answers (hung, or still starting
    // for too long): the launch gives up and runs on its own rather than
    // doing nothing.
    void unansweredLaunchRunsAnyway()
    {
        const QString name = uniqueName();
        QLockFile held(SingleInstance(name).lockFileName());
        QVERIFY(held.tryLock(0));
        QElapsedTimer timer;
        timer.start();
        QCOMPARE(startElsewhere(name, {}, 500), SingleInstance::Role::Failed);
        QVERIFY(timer.elapsed() < 4000);
    }
};

QTEST_GUILESS_MAIN(TestSingleInstance)
#include "tst_singleinstance.moc"
