// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/DockEvents.h"

#include <QCoreApplication>
#include <QtGui/qevent.h>

DockEvents::DockEvents(QObject *parent)
    : QObject(parent)
{
    qApp->installEventFilter(this);
}

bool DockEvents::eventFilter(QObject *watched, QEvent *event)
{
    if (watched != qApp)
        return QObject::eventFilter(watched, event);
    if (event->type() == QEvent::ApplicationStateChange) {
        // Qt sends this for every click on the Dock icon, also while the
        // application is active already.
        if (static_cast<QApplicationStateChangeEvent *>(event)->applicationState() == Qt::ApplicationActive)
            Q_EMIT activated();
    } else if (event->type() == QEvent::Quit && !m_allowQuit) {
        event->accept();
        QMetaObject::invokeMethod(this, &DockEvents::quitRequested, Qt::QueuedConnection);
        return true;
    }
    return QObject::eventFilter(watched, event);
}
