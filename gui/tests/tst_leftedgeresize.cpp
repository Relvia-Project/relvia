// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/LeftEdgeResize.h"

#include <QHeaderView>
#include <QSignalSpy>
#include <QTest>
#include <QTreeWidget>

using namespace Qt::StringLiterals;

class TestLeftEdgeResize : public QObject
{
    Q_OBJECT

    // The x of the divider on a column's left.
    static int leftEdge(QHeaderView *h, int logical) { return h->sectionViewportPosition(logical); }

    static void drag(QHeaderView *h, int x, int dx)
    {
        QWidget *vp = h->viewport();
        const QPoint from(x, vp->height() / 2);
        QTest::mouseMove(vp, from);
        QTest::mousePress(vp, Qt::LeftButton, {}, from);
        QTest::mouseMove(vp, from + QPoint(dx / 2, 0));
        QTest::mouseMove(vp, from + QPoint(dx, 0));
        QTest::mouseRelease(vp, Qt::LeftButton, {}, from + QPoint(dx, 0));
    }

private Q_SLOTS:
    void init()
    {
        // Friend, Name (stretched), Size, Status, as in the download sources.
        m_tree = new QTreeWidget;
        m_tree->setHeaderLabels({u"Friend"_s, u"Name"_s, u"Size"_s, u"Status"_s});
        m_tree->setVerticalScrollBarPolicy(Qt::ScrollBarAlwaysOff);
        QHeaderView *h = m_tree->header();
        h->setStretchLastSection(false);
        h->setSectionResizeMode(1, QHeaderView::Stretch);
        h->resizeSection(0, 120);
        h->resizeSection(2, 80);
        h->resizeSection(3, 150);
        LeftEdgeResize::install(h);
        m_tree->resize(800, 200);
        m_tree->show();
        QVERIFY(QTest::qWaitForWindowExposed(m_tree));
        m_width = h->width();
        QCOMPARE(h->length(), m_width);
    }

    void cleanup() { delete m_tree; }

    // The divider on Size's left (the name's right edge, which Qt doesn't
    // let the user drag) resizes Size; the name gives up the width.
    void dividerRightOfTheNameResizesTheColumnOnItsRight()
    {
        QHeaderView *h = m_tree->header();
        const int name = h->sectionSize(1);
        drag(h, leftEdge(h, 2), -40);
        QCOMPARE(h->sectionSize(2), 120);
        QCOMPARE(h->sectionSize(1), name - 40);
        QCOMPARE(h->sectionSize(3), 150);
        QCOMPARE(h->length(), m_width);
    }

    // Further right too: the divider between Size and Status resizes Status.
    void laterDividersResizeTheColumnOnTheirRight()
    {
        QHeaderView *h = m_tree->header();
        const int name = h->sectionSize(1);
        drag(h, leftEdge(h, 3), 30);
        QCOMPARE(h->sectionSize(3), 120);
        QCOMPARE(h->sectionSize(2), 80);
        QCOMPARE(h->sectionSize(1), name + 30);
        QCOMPARE(h->length(), m_width);
    }

    // Left of the stretched column, dividers work as Qt's do: Friend's right
    // edge resizes Friend.
    void dividersLeftOfTheNameAreQts()
    {
        QHeaderView *h = m_tree->header();
        drag(h, leftEdge(h, 1), 20);
        QCOMPARE(h->sectionSize(0), 140);
        QCOMPARE(h->sectionSize(2), 80);
        QCOMPARE(h->length(), m_width);
    }

    // The name doesn't shrink below the minimum, so the list never scrolls.
    void stopsWhereTheNameRunsOut()
    {
        QHeaderView *h = m_tree->header();
        drag(h, leftEdge(h, 2), -2000);
        QCOMPARE(h->sectionSize(1), h->minimumSectionSize());
        QCOMPARE(h->length(), m_width);
    }

    // Double-clicking the divider fits the column on its right.
    void doubleClickFitsTheColumnOnTheRight()
    {
        QHeaderView *h = m_tree->header();
        QSignalSpy spy(h, &QHeaderView::sectionHandleDoubleClicked);
        const QPoint at(leftEdge(h, 3), h->viewport()->height() / 2);
        QTest::mouseDClick(h->viewport(), Qt::LeftButton, {}, at);
        QCOMPARE(spy.count(), 1);
        QCOMPARE(spy.at(0).at(0).toInt(), 3);
    }

private:
    QTreeWidget *m_tree = nullptr;
    int m_width = 0;
};

QTEST_MAIN(TestLeftEdgeResize)
#include "tst_leftedgeresize.moc"
