# SPDX-License-Identifier: GPL-3.0-or-later
# The program screenshots.sh runs to grab the main window: the GUI's own
# sources, built a second time with capture.cpp in place of main.cpp.
cmake_minimum_required(VERSION 3.21)
project(relvia_capture LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_AUTOMOC ON)

find_package(Qt6 6.8 REQUIRED COMPONENTS Core Gui Widgets Network Test)

get_filename_component(RELVIA_GUI_DIR "${CMAKE_CURRENT_SOURCE_DIR}/../../../gui" ABSOLUTE)
set(RELVIA_BUILD_TESTS OFF CACHE BOOL "" FORCE)
add_subdirectory(${RELVIA_GUI_DIR} gui EXCLUDE_FROM_ALL)

file(GLOB VIEWS ${RELVIA_GUI_DIR}/src/views/*.cpp ${RELVIA_GUI_DIR}/src/views/*.h)
add_executable(relvia-capture capture.cpp ${VIEWS})
target_include_directories(relvia-capture PRIVATE ${RELVIA_GUI_DIR}/src)
target_link_libraries(relvia-capture PRIVATE relvia_client relvia_models Qt6::Widgets Qt6::Test)
target_compile_definitions(relvia-capture PRIVATE RELVIA_VERSION="screenshots")
