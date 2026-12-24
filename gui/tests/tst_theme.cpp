// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/DaemonClient.h"
#include "client/Updates.h"
#include "views/AppStyle.h"
#include "views/UiHelpers.h"
#include "views/UpdateBar.h"

#include <QApplication>
#include <QImage>
#include <QLabel>
#include <QStyleHints>
#include <QTest>

#include <algorithm>
#include <cmath>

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

    // WCAG contrast of the palette's secondary text on its window colour;
    // 4.5 is the least for ordinary text.
    static double secondaryContrast(const QPalette &p)
    {
        const QColor bg = p.color(QPalette::Window);
        const QColor fg = p.color(QPalette::PlaceholderText);
        auto linear = [](double v) { return v <= 0.04045 ? v / 12.92 : std::pow((v + 0.055) / 1.055, 2.4); };
        auto mix = [&](double f, double b) { return linear(f * fg.alphaF() + b * (1 - fg.alphaF())); };
        const double l1 = 0.2126 * mix(fg.redF(), bg.redF()) + 0.7152 * mix(fg.greenF(), bg.greenF())
            + 0.0722 * mix(fg.blueF(), bg.blueF());
        const double l2 = 0.2126 * linear(bg.redF()) + 0.7152 * linear(bg.greenF()) + 0.0722 * linear(bg.blueF());
        return (std::max(l1, l2) + 0.05) / (std::min(l1, l2) + 0.05);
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

    // macOS's placeholder colour was too faint for the text of a page. With
    // the colours it has in light and dark.
    void secondaryTextIsReadable()
    {
        QPalette light = theme(QColor(0xec, 0xec, 0xec), QColor(0, 0, 0, 216), QColor(0, 0, 0, 63));
        QPalette dark = theme(QColor(0x32, 0x32, 0x32), QColor(255, 255, 255, 216), QColor(255, 255, 255, 63));
        for (QPalette *p : {&light, &dark}) {
            QVERIFY(secondaryContrast(*p) < 3);
            AppStyle::strengthenSecondaryText(*p);
            QVERIFY2(secondaryContrast(*p) >= 4.5, qPrintable(QString::number(secondaryContrast(*p))));
        }
    }

    void secondaryTextIsReadableOnMac()
    {
#ifndef Q_OS_MACOS
        QSKIP("macOS only");
#else
        AppStyle::install();
        for (const Qt::ColorScheme scheme : {Qt::ColorScheme::Dark, Qt::ColorScheme::Light}) {
            QGuiApplication::styleHints()->setColorScheme(scheme);
            QTest::qWait(50);
            const double contrast = secondaryContrast(QApplication::palette());
            QVERIFY2(contrast >= 4.5, qPrintable(QString::number(contrast)));
        }
        QGuiApplication::styleHints()->unsetColorScheme();
#endif
    }

    // Qt has no macOS icon for some names, and says nothing: the Browse tab
    // had none.
    void iconsExistOnMac()
    {
#ifndef Q_OS_MACOS
        QSKIP("macOS only");
#else
        using T = QIcon::ThemeIcon;
        for (const T icon : {T::AddressBookNew, T::ApplicationExit, T::Computer, T::ContactNew,
                             T::DialogWarning, T::DocumentProperties, T::DriveHarddisk, T::EditCopy,
                             T::EditDelete, T::FolderOpen, T::GoDown, T::GoUp, T::HelpAbout, T::ListAdd,
                             T::NetworkWired, T::ProcessStop, T::SystemSearch, T::ViewRefresh}) {
            const QImage image = Ui::themeIcon(icon).pixmap(32).toImage();
            bool drawn = false;
            for (int y = 0; y < image.height() && !drawn; ++y) {
                for (int x = 0; x < image.width() && !drawn; ++x)
                    drawn = image.pixelColor(x, y).alpha() > 0;
            }
            QVERIFY2(drawn, qPrintable(u"theme icon %1 is empty"_s.arg(int(icon))));
        }
#endif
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
