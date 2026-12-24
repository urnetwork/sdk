
# Port version 1. GCC refuses the C++ header of 2026.12.22: two structs have two
# fields each with the name of the field's type. Write those types in full, as
# later releases do. Nothing changes for programs that use the fields.
set(_ur_header "${CURRENT_PACKAGES_DIR}/include/urnetwork_sdk.hpp")
file(READ "${_ur_header}" _ur_text)
foreach(_ur_name BlockOverride RouteOverride)
  string(REGEX MATCHALL "\n\tstd::optional<${_ur_name}> ${_ur_name}" _ur_fields "${_ur_text}")
  list(LENGTH _ur_fields _ur_count)
  if(NOT _ur_count EQUAL 2)
    message(FATAL_ERROR "The C++ header has ${_ur_count} fields 'std::optional<${_ur_name}> ${_ur_name}', not 2")
  endif()
  vcpkg_replace_string("${_ur_header}" "std::optional<${_ur_name}> ${_ur_name};" "std::optional<urnet::${_ur_name}> ${_ur_name};")
endforeach()
