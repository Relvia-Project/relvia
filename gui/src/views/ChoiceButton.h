// SPDX-License-Identifier: GPL-3.0-or-later
#pragma once

#include <QCommandLinkButton>

// A command link button for macOS. Qt draws the text of its own at 9 points
// whatever its font is, which is far smaller than other text there (13
// points, and a point is a pixel), beside a green arrow of its own. This one
// takes its text sizes from its font, and draws the arrow in the system's
// accent colour.
class ChoiceButton : public QCommandLinkButton
{
    Q_OBJECT

public:
    using QCommandLinkButton::QCommandLinkButton;

    QSize sizeHint() const override;
    QSize minimumSizeHint() const override;
    int heightForWidth(int width) const override;

protected:
    void paintEvent(QPaintEvent *event) override;

private:
    QFont titleFont() const;
    QFont descriptionFont() const;
};
