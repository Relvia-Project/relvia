# SPDX-License-Identifier: GPL-3.0-or-later

cmake_minimum_required(VERSION 3.21)

project(Relvia
    VERSION 0.0.0
    DESCRIPTION "Relvia desktop GUI"
    LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

# 6.8 is the oldest supported Qt (LTS, shipped by Debian 13).
find_package(Qt6 6.8 REQUIRED COMPONENTS Core Gui Widgets Network)
qt_standard_project_setup(REQUIRES 6.8)

# Release builds pass the version, e.g. -DRELVIA_VERSION=1.2.3.
set(RELVIA_VERSION "${PROJECT_VERSION}" CACHE STRING "Version the GUI reports")
set(RELVIA_PACKAGING_DIR "${CMAKE_CURRENT_SOURCE_DIR}/../packaging")

if(MSVC)
    add_compile_options(/W4 /permissive-)
else()
    add_compile_options(-Wall -Wextra -Wpedantic)
endif()

# --- Daemon client library (no widgets; unit-tested) ------------------------
add_library(relvia_client STATIC
    src/client/ConnectionProfile.cpp
    src/client/ConnectionProfile.h
    src/client/DaemonClient.cpp
    src/client/DaemonClient.h
    src/client/DaemonStatus.cpp
    src/client/DaemonStatus.h
    src/client/DownloadNotices.cpp
    src/client/DownloadNotices.h
    src/client/DownloadProblems.cpp
    src/client/DownloadProblems.h
    src/client/Endpoint.cpp
    src/client/Endpoint.h
    src/client/FileLists.cpp
    src/client/FileLists.h
    src/client/Friends.cpp
    src/client/Friends.h
    src/client/FriendsService.cpp
    src/client/FriendsService.h
    src/client/JsonRpcConnection.cpp
    src/client/JsonRpcConnection.h
    src/client/Pairing.cpp
    src/client/Pairing.h
    src/client/MappingHealth.cpp
    src/client/MappingHealth.h
    src/client/MappingTester.cpp
    src/client/MappingTester.h
    src/client/PathMapping.cpp
    src/client/PathMapping.h
    src/client/RpcError.h
    src/client/RunnableFile.cpp
    src/client/RunnableFile.h
    src/client/SecretStore.cpp
    src/client/SecretStore.h
    src/client/Shares.cpp
    src/client/Shares.h
    src/client/SharesService.cpp
    src/client/SharesService.h
    src/client/SingleInstance.cpp
    src/client/SingleInstance.h
    src/client/Statistics.cpp
    src/client/Statistics.h
    src/client/Transfers.cpp
    src/client/Transfers.h
    src/client/TransfersService.cpp
    src/client/TransfersService.h
    src/client/Updates.cpp
    src/client/Updates.h
)
target_include_directories(relvia_client PUBLIC src)
target_link_libraries(relvia_client PUBLIC Qt6::Core Qt6::Network)
# Controller tokens go to the OS keychain: Credential Manager on Windows,
# the Secret Service (over D-Bus) on Linux.
if(WIN32)
    target_link_libraries(relvia_client PRIVATE advapi32 netapi32)
elseif(UNIX AND NOT APPLE)
    find_package(Qt6 COMPONENTS DBus)
    if(Qt6DBus_FOUND)
        target_link_libraries(relvia_client PUBLIC Qt6::DBus)
        target_compile_definitions(relvia_client PUBLIC RELVIA_HAVE_DBUS)
    endif()
endif()
target_compile_definitions(relvia_client PUBLIC
    QT_DISABLE_DEPRECATED_UP_TO=0x060800
    QT_NO_KEYWORDS)

# --- Item models (Qt Gui, no widgets; unit-tested) ---------------------------
add_library(relvia_models STATIC
    src/models/FriendsModel.cpp
    src/models/FriendsModel.h
    src/models/NewsModel.cpp
    src/models/NewsModel.h
    src/models/SearchModel.cpp
    src/models/SearchModel.h
    src/models/StatusIcon.cpp
    src/models/StatusIcon.h
    src/models/SteadySortProxy.cpp
    src/models/SteadySortProxy.h
    src/models/TransfersModel.cpp
    src/models/TransfersModel.h
)
target_link_libraries(relvia_models PUBLIC relvia_client Qt6::Gui)

# --- GUI executable ----------------------------------------------------------
qt_add_executable(relvia-gui WIN32
    src/main.cpp
    src/views/AddFriendDialog.cpp
    src/views/AddFriendDialog.h
    src/views/AdvancedSettingsPage.cpp
    src/views/AppIcon.cpp
    src/views/AppIcon.h
    src/views/AppSettings.cpp
    src/views/AppSettings.h
    src/views/AppStyle.cpp
    src/views/AppStyle.h
    src/views/BrowsePage.cpp
    src/views/BrowsePage.h
    src/views/ChoiceButton.cpp
    src/views/ChoiceButton.h
    src/views/ConnectionsDialog.cpp
    src/views/ConnectionsDialog.h
    src/views/DesktopNotifications.cpp
    src/views/DesktopNotifications.h
    src/views/DockEvents.cpp
    src/views/DockEvents.h
    src/views/DownloadDetailPane.cpp
    src/views/DownloadDetailPane.h
    src/views/DisconnectedPage.cpp
    src/views/DisconnectedPage.h
    src/views/DownloadActions.cpp
    src/views/DownloadActions.h
    src/views/FileActions.cpp
    src/views/FileActions.h
    src/views/FilterHeader.cpp
    src/views/FilterHeader.h
    src/views/FirstRun.cpp
    src/views/FirstRun.h
    src/views/FriendsPage.cpp
    src/views/FriendsPage.h
    src/views/GeneralSettingsPage.cpp
    src/views/IntroduceDialog.cpp
    src/views/IntroduceDialog.h
    src/views/LeftEdgeResize.cpp
    src/views/LeftEdgeResize.h
    src/views/MainWindow.cpp
    src/views/MainWindow.h
    src/views/MyCodeDialog.cpp
    src/views/MyCodeDialog.h
    src/views/NetworkSettingsPage.cpp
    src/views/PairDialog.cpp
    src/views/PairDialog.h
    src/views/PathMappingsDialog.cpp
    src/views/PathMappingsDialog.h
    src/views/PlaceholderPage.cpp
    src/views/PlaceholderPage.h
    src/views/RemoteFolderDialog.cpp
    src/views/RemoteFolderDialog.h
    src/views/RequestDialog.cpp
    src/views/RequestDialog.h
    src/views/NewsView.cpp
    src/views/NewsView.h
    src/views/SearchPage.cpp
    src/views/SearchPage.h
    src/views/ShareDialog.cpp
    src/views/ShareDialog.h
    src/views/SuggestionsDialog.cpp
    src/views/SuggestionsDialog.h
    src/views/SetupWizard.cpp
    src/views/SetupWizard.h
    src/views/SharingSettingsPage.cpp
    src/views/SharesPage.cpp
    src/views/SharesPage.h
    src/views/SettingsDialog.cpp
    src/views/SettingsDialog.h
    src/views/StatisticsDialog.cpp
    src/views/StatisticsDialog.h
    src/views/TransfersPage.cpp
    src/views/TransfersPage.h
    src/views/TrayIcon.cpp
    src/views/TrayIcon.h
    src/views/UpdateBar.cpp
    src/views/UpdateBar.h
    src/views/UiHelpers.cpp
    src/views/UiHelpers.h
    src/views/WelcomeDialog.cpp
    src/views/WelcomeDialog.h
)
target_link_libraries(relvia-gui PRIVATE relvia_client relvia_models Qt6::Widgets)
# Show in Folder and notifications use freedesktop D-Bus interfaces on Linux
# (Qt6::DBus and RELVIA_HAVE_DBUS come with relvia_client).
target_compile_definitions(relvia-gui PRIVATE RELVIA_VERSION="${RELVIA_VERSION}")
if(WIN32)
    # The icon and version information of the .exe.
    string(REGEX MATCH "^([0-9]+)\\.([0-9]+)\\.([0-9]+)" _v "${RELVIA_VERSION}")
    if(_v)
        set(RELVIA_VERSION_RC "${CMAKE_MATCH_1},${CMAKE_MATCH_2},${CMAKE_MATCH_3},0")
    else()
        set(RELVIA_VERSION_RC "0,0,0,0")
    endif()
    set(RELVIA_ICO "${RELVIA_PACKAGING_DIR}/icons/relvia.ico")
    configure_file(src/relvia.rc.in ${CMAKE_CURRENT_BINARY_DIR}/relvia.rc @ONLY)
    target_sources(relvia-gui PRIVATE ${CMAKE_CURRENT_BINARY_DIR}/relvia.rc)
elseif(APPLE)
    # An application bundle. Its executable keeps the name relvia-gui:
    # "Relvia" would be the same file as the CLI, relvia, beside it.
    # macOS wants plain numbers for the version (no -rc1).
    string(REGEX MATCH "^[0-9]+\\.[0-9]+\\.[0-9]+" RELVIA_VERSION_MAC "${RELVIA_VERSION}")
    if(NOT RELVIA_VERSION_MAC)
        set(RELVIA_VERSION_MAC "0.0.0")
    endif()
    configure_file(${RELVIA_PACKAGING_DIR}/macos/Info.plist.in
        ${CMAKE_CURRENT_BINARY_DIR}/Info.plist @ONLY)
    set(RELVIA_ICNS "${RELVIA_PACKAGING_DIR}/icons/relvia.icns")
    set_source_files_properties(${RELVIA_ICNS} PROPERTIES MACOSX_PACKAGE_LOCATION Resources)
    target_sources(relvia-gui PRIVATE ${RELVIA_ICNS})
    set_target_properties(relvia-gui PROPERTIES
        MACOSX_BUNDLE ON
        MACOSX_BUNDLE_INFO_PLIST ${CMAKE_CURRENT_BINARY_DIR}/Info.plist)
endif()

include(GNUInstallDirs)
install(TARGETS relvia-gui
    RUNTIME DESTINATION ${CMAKE_INSTALL_BINDIR}
    BUNDLE DESTINATION .)
if(UNIX AND NOT APPLE)
    install(FILES ${RELVIA_PACKAGING_DIR}/linux/relvia.desktop
            DESTINATION ${CMAKE_INSTALL_DATADIR}/applications)
    foreach(size 16 22 24 32 48 64 128 256 512)
        install(FILES ${RELVIA_PACKAGING_DIR}/icons/relvia-${size}.png
                DESTINATION ${CMAKE_INSTALL_DATADIR}/icons/hicolor/${size}x${size}/apps
                RENAME relvia.png)
    endforeach()
    install(FILES ${RELVIA_PACKAGING_DIR}/icons/relvia.svg
            DESTINATION ${CMAKE_INSTALL_DATADIR}/icons/hicolor/scalable/apps)
endif()

# Renders views/AppIcon to packaging/icons (run by hand after changing it).
add_executable(relvia-render-icons EXCLUDE_FROM_ALL
    tools/render-icons.cpp
    src/views/AppIcon.cpp
    src/views/AppIcon.h)
target_include_directories(relvia-render-icons PRIVATE src)
target_link_libraries(relvia-render-icons PRIVATE Qt6::Gui)

# `cmake --build --preset <p> --target run` starts the GUI with the preset's
# environment (Qt and compiler DLLs on PATH).
add_custom_target(run
    COMMAND relvia-gui
    DEPENDS relvia-gui
    WORKING_DIRECTORY ${CMAKE_BINARY_DIR}
    USES_TERMINAL)

# --- Tests -------------------------------------------------------------------
option(RELVIA_BUILD_TESTS "Build unit tests" ON)
if(RELVIA_BUILD_TESTS)
    enable_testing()
    find_package(Qt6 REQUIRED COMPONENTS Test)
    add_subdirectory(tests)
endif()
