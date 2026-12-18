// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include "client/PathMapping.h"

#include <QHash>
#include <QObject>

#include <functional>
#include <optional>

class DaemonClient;

// Keeps the result of Test mapping for each of the current profile's
// mappings (§9a): every enabled rule is checked when the profile connects
// and when the mappings change, and a rule whose last check failed is
// checked again before an Open action uses it.
class MappingHealth : public QObject
{
    Q_OBJECT

public:
    struct Result
    {
        MappingCheck check = MappingCheck::Ok;
        QString detail;
        // Not found, mismatch or error. Partial counts as working: the
        // folders may just be out of sync.
        bool failed() const
        {
            return check == MappingCheck::NotFound || check == MappingCheck::Mismatch
                   || check == MappingCheck::Error;
        }
    };

    explicit MappingHealth(DaemonClient *client, QObject *parent = nullptr);

    // The enabled rule that translates daemonPath (the longest match).
    std::optional<PathMapping> ruleFor(const QString &daemonPath) const;
    // The last check of a rule, if it has finished.
    std::optional<Result> result(const PathMapping &rule) const;
    bool isChecking() const { return m_pending > 0; }

    // Calls done with the result for the rule covering daemonPath: the last
    // one if it worked, else after checking it again. Paths no rule covers
    // (and the local profile) are fine.
    void ensure(const QString &daemonPath, QObject *context, std::function<void(const Result &)> done);

    void checkAll();

Q_SIGNALS:
    // A check finished.
    void checked(const PathMapping &rule, const MappingHealth::Result &result);

private:
    void onClientState();
    void check(const PathMapping &rule, std::function<void(const Result &)> done);
    static QString key(const PathMapping &rule);

    DaemonClient *m_client;
    bool m_connected = false;
    quint64 m_generation = 0;
    int m_pending = 0;
    QHash<QString, Result> m_results;
};
