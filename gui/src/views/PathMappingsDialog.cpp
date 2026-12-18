// SPDX-License-Identifier: GPL-3.0-or-later
#include "views/PathMappingsDialog.h"

#include "client/DaemonClient.h"
#include "client/MappingTester.h"
#include "views/RemoteFolderDialog.h"
#include "views/UiHelpers.h"

#include <QDialogButtonBox>
#include <QDir>
#include <QFileDialog>
#include <QHBoxLayout>
#include <QHeaderView>
#include <QLabel>
#include <QPushButton>
#include <QTableWidget>
#include <QVBoxLayout>

using namespace Qt::StringLiterals;

PathMappingsDialog::PathMappingsDialog(DaemonClient *client, const ConnectionProfile &profile,
                                       QWidget *parent)
    : QDialog(parent)
    , m_client(client)
    , m_profile(profile)
    , m_table(new QTableWidget(0, 3, this))
    , m_detail(new QLabel(this))
    , m_add(new QPushButton(tr("&Add"), this))
    , m_remove(new QPushButton(tr("&Remove"), this))
    , m_up(new QPushButton(tr("Move &Up"), this))
    , m_down(new QPushButton(tr("Move &Down"), this))
    , m_browseDaemon(new QPushButton(tr("Daemon &Folder…"), this))
    , m_browseLocal(new QPushButton(tr("&Local Folder…"), this))
    , m_test(new QPushButton(tr("&Test Mapping"), this))
{
    setWindowTitle(tr("Path Mappings for %1").arg(profile.name));
    resize(760, 400);

    auto *intro = new QLabel(
        tr("If the daemon's folders are also mounted on this computer (a mapped drive or a "
           "network share), tell Relvia where, so it can open files and pick folders locally. "
           "Tick a rule to use it."),
        this);
    intro->setWordWrap(true);

    m_table->setHorizontalHeaderLabels({tr("Daemon path"), tr("Local path"), tr("Test")});
    m_table->horizontalHeader()->setSectionResizeMode(DaemonCol, QHeaderView::Stretch);
    m_table->horizontalHeader()->setSectionResizeMode(LocalCol, QHeaderView::Stretch);
    m_table->horizontalHeader()->resizeSection(ResultCol, 90);
    m_table->verticalHeader()->hide();
    m_table->setTextElideMode(Qt::ElideMiddle);
    m_table->setWordWrap(false);
    m_table->setSelectionBehavior(QAbstractItemView::SelectRows);
    m_table->setSelectionMode(QAbstractItemView::SingleSelection);
    m_table->setAccessibleName(tr("Path mappings"));
    m_detail->setWordWrap(true);
    Ui::makeSecondary(m_detail);

    for (const PathMapping &m : profile.mappings)
        addRow(m);

    m_browseDaemon->setToolTip(canUseDaemon() ? QString()
                                              : tr("Connect to %1 to browse its folders").arg(profile.name));
    auto *side = new QVBoxLayout;
    for (QPushButton *b : {m_add, m_remove, m_up, m_down, m_browseDaemon, m_browseLocal, m_test})
        side->addWidget(b);
    side->insertSpacing(4, 12);
    side->insertSpacing(7, 12);
    side->addStretch();
    auto *row = new QHBoxLayout;
    row->addWidget(m_table, 1);
    row->addLayout(side);

    auto *buttons = new QDialogButtonBox(QDialogButtonBox::Save | QDialogButtonBox::Cancel, this);
    auto *layout = new QVBoxLayout(this);
    layout->addWidget(intro);
    layout->addLayout(row, 1);
    layout->addWidget(m_detail);
    layout->addWidget(buttons);

    connect(buttons, &QDialogButtonBox::accepted, this, &QDialog::accept);
    connect(buttons, &QDialogButtonBox::rejected, this, &QDialog::reject);
    connect(m_add, &QPushButton::clicked, this, [this] {
        addRow({});
        m_table->setCurrentCell(m_table->rowCount() - 1, DaemonCol);
        m_table->editItem(m_table->item(m_table->rowCount() - 1, DaemonCol));
    });
    connect(m_remove, &QPushButton::clicked, this, [this] {
        if (m_table->currentRow() >= 0)
            m_table->removeRow(m_table->currentRow());
        updateButtons();
    });
    connect(m_up, &QPushButton::clicked, this, [this] { moveRow(-1); });
    connect(m_down, &QPushButton::clicked, this, [this] { moveRow(1); });
    connect(m_browseDaemon, &QPushButton::clicked, this, &PathMappingsDialog::browseDaemon);
    connect(m_browseLocal, &QPushButton::clicked, this, &PathMappingsDialog::browseLocal);
    connect(m_test, &QPushButton::clicked, this, [this] { testRow(m_table->currentRow()); });
    connect(m_table, &QTableWidget::itemSelectionChanged, this, &PathMappingsDialog::updateButtons);
    connect(m_table, &QTableWidget::itemChanged, this, [this](QTableWidgetItem *item) {
        if (item->column() != ResultCol && m_table->item(item->row(), ResultCol))
            m_table->item(item->row(), ResultCol)->setText({});
    });
    updateButtons();
}

bool PathMappingsDialog::canUseDaemon() const
{
    return m_client && m_client->profile().id == m_profile.id
           && m_client->state() == DaemonClient::State::Connected;
}

void PathMappingsDialog::addRow(const PathMapping &m)
{
    const int row = m_table->rowCount();
    m_table->insertRow(row);
    auto *daemon = new QTableWidgetItem(m.daemonPath);
    daemon->setFlags(daemon->flags() | Qt::ItemIsUserCheckable);
    daemon->setCheckState(m.enabled ? Qt::Checked : Qt::Unchecked);
    m_table->setItem(row, DaemonCol, daemon);
    m_table->setItem(row, LocalCol, new QTableWidgetItem(m.localPath));
    auto *result = new QTableWidgetItem;
    result->setFlags(Qt::ItemIsEnabled | Qt::ItemIsSelectable);
    m_table->setItem(row, ResultCol, result);
    updateButtons();
}

void PathMappingsDialog::addSuggested(const QString &daemonPath)
{
    addRow({PathMapper::suggestRoot(daemonPath, m_client && m_client->daemonIsWindows()), {}, true});
    m_table->setCurrentCell(m_table->rowCount() - 1, LocalCol);
}

QList<PathMapping> PathMappingsDialog::mappings() const
{
    QList<PathMapping> out;
    for (int r = 0; r < m_table->rowCount(); ++r) {
        PathMapping m{m_table->item(r, DaemonCol)->text().trimmed(),
                      m_table->item(r, LocalCol)->text().trimmed(),
                      m_table->item(r, DaemonCol)->checkState() == Qt::Checked};
        if (!m.daemonPath.isEmpty() || !m.localPath.isEmpty())
            out.append(m);
    }
    return out;
}

void PathMappingsDialog::moveRow(int delta)
{
    const int row = m_table->currentRow();
    const int to = row + delta;
    if (row < 0 || to < 0 || to >= m_table->rowCount())
        return;
    for (int c = 0; c < m_table->columnCount(); ++c) {
        QTableWidgetItem *a = m_table->takeItem(row, c);
        QTableWidgetItem *b = m_table->takeItem(to, c);
        m_table->setItem(row, c, b);
        m_table->setItem(to, c, a);
    }
    m_table->setCurrentCell(to, m_table->currentColumn());
}

void PathMappingsDialog::browseDaemon()
{
    const int row = m_table->currentRow();
    if (row < 0 || !canUseDaemon())
        return;
    const QString dir = RemoteFolderDialog::getFolder(m_client, this, tr("Choose the Daemon Folder"),
                                                      m_table->item(row, DaemonCol)->text());
    if (!dir.isEmpty())
        m_table->item(row, DaemonCol)->setText(dir);
}

void PathMappingsDialog::browseLocal()
{
    const int row = m_table->currentRow();
    if (row < 0)
        return;
    const QString dir = QFileDialog::getExistingDirectory(this, tr("Choose the Local Folder"),
                                                          m_table->item(row, LocalCol)->text());
    if (!dir.isEmpty())
        m_table->item(row, LocalCol)->setText(QDir::toNativeSeparators(dir));
}

void PathMappingsDialog::testRow(int row)
{
    if (row < 0 || !canUseDaemon())
        return;
    const PathMapping m{m_table->item(row, DaemonCol)->text().trimmed(),
                        m_table->item(row, LocalCol)->text().trimmed(), true};
    QTableWidgetItem *result = m_table->item(row, ResultCol);
    result->setText(tr("Testing…"));
    m_test->setEnabled(false);
    testPathMapping(m_client, m, this, [this, result](MappingCheck check, const QString &detail) {
        result->setText(mappingCheckLabel(check));
        result->setToolTip(detail);
        m_detail->setText(Ui::sentence(detail));
        updateButtons();
    });
}

void PathMappingsDialog::updateButtons()
{
    const int row = m_table->currentRow();
    const bool sel = row >= 0 && row < m_table->rowCount();
    m_remove->setEnabled(sel);
    m_up->setEnabled(sel && row > 0);
    m_down->setEnabled(sel && row + 1 < m_table->rowCount());
    m_browseDaemon->setEnabled(sel && canUseDaemon());
    m_browseLocal->setEnabled(sel);
    m_test->setEnabled(sel && canUseDaemon());
    m_test->setToolTip(canUseDaemon() ? tr("Compare the two folders' contents")
                                      : tr("Connect to %1 to test mappings").arg(m_profile.name));
}
