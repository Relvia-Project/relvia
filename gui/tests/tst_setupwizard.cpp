// SPDX-License-Identifier: GPL-3.0-or-later
#include "client/DaemonClient.h"
#include "client/FriendsService.h"
#include "client/SharesService.h"
#include "client/TransfersService.h"
#include "client/Updates.h"
#include "views/SetupWizard.h"

#include <QTest>

class TestSetupWizard : public QObject
{
    Q_OBJECT

private Q_SLOTS:
    // On Windows (Qt 6.8) QWizard uses AeroStyle, which draws its own title
    // into a DWM-extended frame: always light, below the real title bar, and
    // flickering while the window is dragged. The wizard must look like every
    // other dialog.
    void usesOrdinaryWindowFrame()
    {
        DaemonClient client;
        FriendsService friends(&client);
        SharesService shares(&client);
        TransfersService transfers(&client);
        UpdateService updates(&client);
        SetupWizard wizard(&client, &friends, &shares, &transfers, &updates);
        // Qt 6.8 picks AeroStyle when the wizard is shown, not when it's made.
        wizard.show();
        QVERIFY(QTest::qWaitForWindowExposed(&wizard));
        QVERIFY(wizard.wizardStyle() != QWizard::AeroStyle);
    }
};

QTEST_MAIN(TestSetupWizard)
#include "tst_setupwizard.moc"
