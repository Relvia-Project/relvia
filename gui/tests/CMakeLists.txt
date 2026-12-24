# SPDX-License-Identifier: GPL-3.0-or-later

foreach(name endpoint jsonrpc daemonclient pairing friends shares pathmapping filelists transfers runnablefile singleinstance secretstore updates)
    qt_add_executable(tst_${name} tst_${name}.cpp)
    target_link_libraries(tst_${name} PRIVATE relvia_client relvia_models Qt6::Test)
    add_test(NAME ${name} COMMAND tst_${name})
    # Without a console window (ctest, CI, IDEs), Qt on Windows sends test
    # output to the debugger instead of stdout/stderr.
    set_tests_properties(${name} PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")
endforeach()

# Not at the same time: secretstore puts a fake Secret Service on the session
# bus, and pairing uses whichever one it finds there.
set_tests_properties(pairing secretstore PROPERTIES RESOURCE_LOCK secret_service)

# Widgets: built from the view sources it needs, since the views are part of
# the executable rather than a library.
qt_add_executable(tst_setupwizard
    tst_setupwizard.cpp
    ../src/views/MyCodeDialog.cpp
    ../src/views/SetupWizard.cpp
    ../src/views/FileActions.cpp
    ../src/views/RemoteFolderDialog.cpp
    ../src/views/UiHelpers.cpp)
target_include_directories(tst_setupwizard PRIVATE ../src)
target_link_libraries(tst_setupwizard PRIVATE relvia_client relvia_models Qt6::Widgets Qt6::Test)
add_test(NAME setupwizard COMMAND tst_setupwizard)
set_tests_properties(setupwizard PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

qt_add_executable(tst_firstrun
    tst_firstrun.cpp
    ../src/views/ChoiceButton.cpp
    ../src/views/FirstRun.cpp
    ../src/views/PairDialog.cpp
    ../src/views/UiHelpers.cpp
    ../src/views/WelcomeDialog.cpp)
target_include_directories(tst_firstrun PRIVATE ../src)
target_link_libraries(tst_firstrun PRIVATE relvia_client relvia_models Qt6::Widgets Qt6::Test)
add_test(NAME firstrun COMMAND tst_firstrun)
set_tests_properties(firstrun PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

qt_add_executable(tst_browsepage
    tst_browsepage.cpp
    ../src/views/AppSettings.cpp
    ../src/views/BrowsePage.cpp
    ../src/views/DownloadActions.cpp
    ../src/views/FileActions.cpp
    ../src/views/FilterHeader.cpp
    ../src/views/LeftEdgeResize.cpp
    ../src/views/RemoteFolderDialog.cpp
    ../src/views/UiHelpers.cpp)
target_include_directories(tst_browsepage PRIVATE ../src)
target_link_libraries(tst_browsepage PRIVATE relvia_client relvia_models Qt6::Widgets Qt6::Test)
add_test(NAME browsepage COMMAND tst_browsepage)
set_tests_properties(browsepage PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

qt_add_executable(tst_searchpage
    tst_searchpage.cpp
    ../src/views/AppSettings.cpp
    ../src/views/DownloadActions.cpp
    ../src/views/FileActions.cpp
    ../src/views/LeftEdgeResize.cpp
    ../src/views/NewsView.cpp
    ../src/views/RemoteFolderDialog.cpp
    ../src/views/SearchPage.cpp
    ../src/views/UiHelpers.cpp)
target_include_directories(tst_searchpage PRIVATE ../src)
target_link_libraries(tst_searchpage PRIVATE relvia_client relvia_models Qt6::Widgets Qt6::Test)
add_test(NAME searchpage COMMAND tst_searchpage)
set_tests_properties(searchpage PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

qt_add_executable(tst_friendspage
    tst_friendspage.cpp
    ../src/views/AddFriendDialog.cpp
    ../src/views/FriendsPage.cpp
    ../src/views/IntroduceDialog.cpp
    ../src/views/LeftEdgeResize.cpp
    ../src/views/MyCodeDialog.cpp
    ../src/views/RequestDialog.cpp
    ../src/views/SuggestionsDialog.cpp
    ../src/views/UiHelpers.cpp)
target_include_directories(tst_friendspage PRIVATE ../src)
target_link_libraries(tst_friendspage PRIVATE relvia_client relvia_models Qt6::Widgets Qt6::Test)
add_test(NAME friendspage COMMAND tst_friendspage)
set_tests_properties(friendspage PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

qt_add_executable(tst_leftedgeresize
    tst_leftedgeresize.cpp
    ../src/views/LeftEdgeResize.cpp)
target_include_directories(tst_leftedgeresize PRIVATE ../src)
target_link_libraries(tst_leftedgeresize PRIVATE Qt6::Widgets Qt6::Test)
add_test(NAME leftedgeresize COMMAND tst_leftedgeresize)
set_tests_properties(leftedgeresize PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

qt_add_executable(tst_transferspage
    tst_transferspage.cpp
    ../src/views/DownloadDetailPane.cpp
    ../src/views/FileActions.cpp
    ../src/views/LeftEdgeResize.cpp
    ../src/views/RemoteFolderDialog.cpp
    ../src/views/TransfersPage.cpp
    ../src/views/UiHelpers.cpp)
target_include_directories(tst_transferspage PRIVATE ../src)
target_link_libraries(tst_transferspage PRIVATE relvia_client relvia_models Qt6::Widgets Qt6::Test)
add_test(NAME transferspage COMMAND tst_transferspage)
set_tests_properties(transferspage PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

qt_add_executable(tst_statisticsdialog
    tst_statisticsdialog.cpp
    ../src/views/StatisticsDialog.cpp
    ../src/views/UiHelpers.cpp)
target_include_directories(tst_statisticsdialog PRIVATE ../src)
target_link_libraries(tst_statisticsdialog PRIVATE relvia_client relvia_models Qt6::Widgets Qt6::Test)
add_test(NAME statisticsdialog COMMAND tst_statisticsdialog)
set_tests_properties(statisticsdialog PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

qt_add_executable(tst_theme
    tst_theme.cpp
    ../src/views/AppStyle.cpp
    ../src/views/UiHelpers.cpp
    ../src/views/UpdateBar.cpp)
target_include_directories(tst_theme PRIVATE ../src)
target_link_libraries(tst_theme PRIVATE relvia_client relvia_models Qt6::Widgets Qt6::Test)
add_test(NAME theme COMMAND tst_theme)
set_tests_properties(theme PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

qt_add_executable(tst_dockevents
    tst_dockevents.cpp
    ../src/views/DockEvents.cpp
    ../src/views/DockEvents.h)
target_include_directories(tst_dockevents PRIVATE ../src)
target_link_libraries(tst_dockevents PRIVATE Qt6::Gui Qt6::Test)
add_test(NAME dockevents COMMAND tst_dockevents)
set_tests_properties(dockevents PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

qt_add_executable(tst_desktopnotifications
    tst_desktopnotifications.cpp
    ../src/views/DesktopNotifications.cpp
    ../src/views/DesktopNotifications.h)
target_include_directories(tst_desktopnotifications PRIVATE ../src)
target_link_libraries(tst_desktopnotifications PRIVATE relvia_client Qt6::Gui Qt6::Test)
add_test(NAME desktopnotifications COMMAND tst_desktopnotifications)
set_tests_properties(desktopnotifications PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")

# SettingsDialog.h declares every settings page, so all of them are built.
qt_add_executable(tst_generalsettings
    tst_generalsettings.cpp
    ../src/views/AdvancedSettingsPage.cpp
    ../src/views/AppSettings.cpp
    ../src/views/FileActions.cpp
    ../src/views/GeneralSettingsPage.cpp
    ../src/views/NetworkSettingsPage.cpp
    ../src/views/RemoteFolderDialog.cpp
    ../src/views/SettingsDialog.cpp
    ../src/views/SharingSettingsPage.cpp
    ../src/views/UiHelpers.cpp)
target_include_directories(tst_generalsettings PRIVATE ../src)
target_link_libraries(tst_generalsettings PRIVATE relvia_client relvia_models Qt6::Widgets Qt6::Test)
add_test(NAME generalsettings COMMAND tst_generalsettings)
set_tests_properties(generalsettings PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")
