// Empty shared object used only at link time. Its SONAME gives the game
// code the DT_NEEDED entries it needs (libc, libdl, liblog, and the renamed
// Yaha library for the loader); the real libraries are found on the device.
#![no_std]

#[panic_handler]
fn panic(_: &core::panic::PanicInfo) -> ! {
    loop {}
}
