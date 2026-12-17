cmake_minimum_required(VERSION 3.20)
project(beam-engine LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

set(LIBDATACHANNEL_SRC_DIR "" CACHE PATH "Path to libdatachannel source")
set(LIBDATACHANNEL_BUILD_DIR "" CACHE PATH "Path to libdatachannel build dir")

if(WIN32)
    set(NV_CODEC_HEADERS_DIR "" CACHE PATH "Path to nv-codec-headers/include")
    set(MBEDTLS_LIB_DIR "" CACHE PATH "Path to mbedtls static libs")
    set(OPUS_INC_DIR "" CACHE PATH "Path to opus include dir")
    set(OPUS_LIB_DIR "" CACHE PATH "Path to opus static libs")

    add_executable(beam-engine
        src/main.cpp
        src/dxgi_capture.cpp
        src/nvenc_encoder.cpp
        src/mf_encoder.cpp
        src/wasapi_audio.cpp
        src/win_input.cpp
        src/win_gamepad.cpp
    )

    target_include_directories(beam-engine PRIVATE
        "${NV_CODEC_HEADERS_DIR}"
        "${LIBDATACHANNEL_SRC_DIR}/include"
        "${OPUS_INC_DIR}"
    )

    target_compile_definitions(beam-engine PRIVATE
        WIN32_LEAN_AND_MEAN
        NOMINMAX
        RTC_STATIC
    )

    target_link_libraries(beam-engine PRIVATE
        "${LIBDATACHANNEL_BUILD_DIR}/libdatachannel.a"
        "${LIBDATACHANNEL_BUILD_DIR}/deps/libjuice/libjuice.a"
        "${LIBDATACHANNEL_BUILD_DIR}/deps/usrsctp/usrsctplib/libusrsctp.a"
        "${LIBDATACHANNEL_BUILD_DIR}/deps/libsrtp/libsrtp2.a"
        "${MBEDTLS_LIB_DIR}/libmbedtls.a"
        "${MBEDTLS_LIB_DIR}/libmbedx509.a"
        "${MBEDTLS_LIB_DIR}/libmbedcrypto.a"
        "${OPUS_LIB_DIR}/libopus.a"
        d3d11 dxgi mfplat mfuuid ole32 ws2_32 iphlpapi bcrypt crypt32 winmm
    )

    if(MINGW)
        target_link_options(beam-engine PRIVATE -static -static-libgcc -static-libstdc++ -Wl,-Bstatic -lpthread)
    endif()
else()
    # Experimental Linux X11 desktop engine
    find_package(PkgConfig REQUIRED)
    pkg_check_modules(X11 REQUIRED x11 xext xtst)
    pkg_check_modules(FFMPEG REQUIRED libavcodec libavutil libswscale)
    find_package(OpenSSL REQUIRED)
    find_package(Threads REQUIRED)

    add_executable(beam-engine src/linux_main.cpp)
    target_include_directories(beam-engine PRIVATE
        "${LIBDATACHANNEL_SRC_DIR}/include"
        ${X11_INCLUDE_DIRS}
        ${FFMPEG_INCLUDE_DIRS}
    )
    target_compile_definitions(beam-engine PRIVATE RTC_STATIC)
    target_link_libraries(beam-engine PRIVATE
        "${LIBDATACHANNEL_BUILD_DIR}/libdatachannel.a"
        "${LIBDATACHANNEL_BUILD_DIR}/deps/libjuice/libjuice.a"
        "${LIBDATACHANNEL_BUILD_DIR}/deps/usrsctp/usrsctplib/libusrsctp.a"
        "${LIBDATACHANNEL_BUILD_DIR}/deps/libsrtp/libsrtp2.a"
        ${X11_LIBRARIES}
        ${FFMPEG_LIBRARIES}
        OpenSSL::SSL
        OpenSSL::Crypto
        Threads::Threads
    )
endif()
