# SPDX-License-Identifier: GPL-3.0-or-later

foreach(name endpoint jsonrpc daemonclient pairing friends shares pathmapping filelists transfers runnablefile singleinstance secretstore updates)
    qt_add_executable(tst_${name} tst_${name}.cpp)
    target_link_libraries(tst_${name} PRIVATE relvia_client relvia_models Qt6::Test)
    add_test(NAME ${name} COMMAND tst_${name})
    # Without a console window (ctest, CI, IDEs), Qt on Windows sends test
    # output to the debugger instead of stdout/stderr.
    set_tests_properties(${name} PROPERTIES ENVIRONMENT "QT_FORCE_STDERR_LOGGING=1")
endforeach()
