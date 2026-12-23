// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/DaemonClient.h"
#include "client/Updates.h"
#include "views/UiHelpers.h"
#include "views/UpdateBar.h"

#include <QApplication>
#include <QImage>
#include <QLabel>
#include <QStyleHints>
#include <QTest>

using namespace Qt::StringLiterals;

// Switching between light and dark while the windows are open.
class TestTheme : public QObject
{
    Q_OBJECT

    static QPalette theme(const QColor &background, const QColor &text, const QColor &secondary)
    {
        QPalette p;
        p.setColor(QPalette::Window, background);
        p.setColor(QPalette::Base, background);
        p.setColor(QPalette::WindowText, text);
        p.setColor(QPalette::Text, text);
        p.setColor(QPalette::PlaceholderText, secondary);
        return p;
    }

    // Whether anything in the widget is painted in about this colour.
    static bool paints(QWidget &w, const QColor &c)
    {
        const QImage image = w.grab().toImage();
        for (int y = 0; y < image.height(); ++y) {
            for (int x = 0; x < image.width(); ++x) {
                const QColor p = image.pixelColor(x, y);
                if (qAbs(p.red() - c.red()) + qAbs(p.green() - c.green()) + qAbs(p.blue() - c.blue()) < 90)
                    return true;
            }
        }
        return false;
    }

private Q_SLOTS:
    void cleanup() { QApplication::setPalette(QPalette()); }

    void secondaryTextFollows_data()
    {
        QTest::addColumn<QString>("text");
        QTest::addColumn<bool>("selectable");
        QTest::addColumn<bool>("onBase");
        QTest::newRow("plain") << u"MMMM"_s << false << false;
        QTest::newRow("selectable") << u"MMMM"_s << true << false;
        QTest::newRow("rich") << u"<ul><li>MMMM</li></ul>"_s << false << false;
        QTest::newRow("in a list") << u"MMMM"_s << false << true;
    }

    void secondaryTextFollows()
    {
        QFETCH(QString, text);
        QFETCH(bool, selectable);
        QFETCH(bool, onBase);
        QApplication::setPalette(theme(Qt::white, Qt::black, Qt::red));
        QWidget window;
        if (onBase)
            window.setBackgroundRole(QPalette::Base);
        window.setAutoFillBackground(true);
        QLabel label(text, &window);
        QFont font = label.font();
        font.setPixelSize(40); // strokes wide enough for a pixel of pure colour
        font.setBold(true);
        label.setFont(font);
        if (selectable)
            label.setTextInteractionFlags(Qt::TextSelectableByMouse);
        Ui::makeSecondary(&label);
        label.adjustSize();
        window.resize(label.size());
        window.show();
        QVERIFY(QTest::qWaitForWindowExposed(&window));
        QVERIFY(paints(window, Qt::red));

        QApplication::setPalette(theme(Qt::black, Qt::white, Qt::blue));
        QCoreApplication::processEvents();
        QVERIFY(paints(window, Qt::blue));
        QVERIFY(!paints(window, Qt::red));
    }

    // As the system does it, where the platform can.
    void secondaryTextFollowsColorScheme()
    {
        QLabel label(u"Text"_s);
        Ui::makeSecondary(&label);
        label.show();
        for (const Qt::ColorScheme scheme : {Qt::ColorScheme::Dark, Qt::ColorScheme::Light}) {
            QGuiApplication::styleHints()->setColorScheme(scheme);
            QTest::qWait(50);
            QCOMPARE(label.palette().color(label.foregroundRole()),
                     QApplication::palette().color(QPalette::PlaceholderText));
        }
        QGuiApplication::styleHints()->unsetColorScheme();
    }

    // The bar's tinted background has to change with its text.
    void updateBarFollows()
    {
        QApplication::setPalette(theme(Qt::white, Qt::black, Qt::red));
        DaemonClient client;
        UpdateService updates(&client);
        QWidget window;
        UpdateBar bar(&client, &updates, &window);
        QVERIFY(bar.palette().color(QPalette::Window).lightness() > 150);
        QApplication::setPalette(theme(Qt::black, Qt::white, Qt::blue));
        QCoreApplication::processEvents();
        QVERIFY(bar.palette().color(QPalette::Window).lightness() < 100);
        QCOMPARE(bar.palette().color(QPalette::WindowText), QColor(Qt::white));
    }
};

QTEST_MAIN(TestTheme)
#include "tst_theme.moc"
