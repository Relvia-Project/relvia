// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QObject>

// What macOS tells an application rather than one of its windows: that its
// Dock icon was clicked (or it was opened again), and that it should quit
// (from the Dock's menu, or because the user logs out). Left to itself, Qt
// does nothing visible for the first while the window is hidden, and for
// the second closes the windows and leaves without stopping the daemon.
class DockEvents : public QObject
{
    Q_OBJECT

public:
    // Watches qApp's events from now on.
    explicit DockEvents(QObject *parent = nullptr);

    // From now on Qt quits the application as usual.
    void allowQuit() { m_allowQuit = true; }

    bool eventFilter(QObject *watched, QEvent *event) override;

Q_SIGNALS:
    void activated();
    void quitRequested(); // emitted from the event loop, not inside the event

private:
    bool m_allowQuit = false;
};
