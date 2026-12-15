//! IL2CPP runtime access through the exported C API of libil2cpp.so.
//!
//! Managed methods are called through their compiled method pointers with the
//! IL2CPP ABI: instance methods take `this` first, every method takes its
//! `MethodInfo*` last, and value types larger than 16 bytes are passed by
//! address. Value-type `this` pointers point at the unboxed data.

use alloc::string::String;
use alloc::vec::Vec;
use core::ffi::{c_char, c_void, CStr};
use core::ptr::null_mut;

use crate::sys;

pub type Ptr = *mut c_void;

/// Offset of the first element in an IL2CPP array on 64-bit targets.
pub const ARRAY_DATA: usize = 0x20;
/// Offset of the length field in an IL2CPP array on 64-bit targets.
pub const ARRAY_LENGTH: usize = 0x18;
/// Size of the object header (klass + monitor) preceding instance fields.
pub const OBJECT_HEADER: usize = 0x10;

macro_rules! api {
    ($($name:ident: fn($($arg:ty),*) $(-> $ret:ty)?;)*) => {
        #[allow(non_snake_case)]
        pub struct Api { $(pub $name: unsafe extern "C" fn($($arg),*) $(-> $ret)?,)* }

        impl Api {
            unsafe fn load(handle: Ptr) -> Option<Api> {
                Some(Api { $($name: {
                    let symbol = sys::dlsym(handle, concat!(stringify!($name), "\0").as_ptr() as *const c_char);
                    if symbol.is_null() {
                        crate::error!("missing IL2CPP export {}", stringify!($name));
                        return None;
                    }
                    core::mem::transmute::<Ptr, unsafe extern "C" fn($($arg),*) $(-> $ret)?>(symbol)
                },)* })
            }
        }
    };
}

api! {
    il2cpp_domain_get: fn() -> Ptr;
    il2cpp_thread_attach: fn(Ptr) -> Ptr;
    il2cpp_domain_get_assemblies: fn(Ptr, *mut usize) -> *const Ptr;
    il2cpp_assembly_get_image: fn(Ptr) -> Ptr;
    il2cpp_image_get_name: fn(Ptr) -> *const c_char;
    il2cpp_class_from_name: fn(Ptr, *const c_char, *const c_char) -> Ptr;
    il2cpp_class_get_methods: fn(Ptr, *mut Ptr) -> Ptr;
    il2cpp_class_get_nested_types: fn(Ptr, *mut Ptr) -> Ptr;
    il2cpp_class_get_name: fn(Ptr) -> *const c_char;
    il2cpp_class_get_field_from_name: fn(Ptr, *const c_char) -> Ptr;
    il2cpp_class_array_element_size: fn(Ptr) -> i32;
    il2cpp_class_get_type: fn(Ptr) -> Ptr;
    il2cpp_class_from_type: fn(Ptr) -> Ptr;
    il2cpp_runtime_class_init: fn(Ptr);
    il2cpp_method_get_name: fn(Ptr) -> *const c_char;
    il2cpp_method_get_param_count: fn(Ptr) -> u32;
    il2cpp_method_get_param: fn(Ptr, u32) -> Ptr;
    il2cpp_type_get_name: fn(Ptr) -> *mut c_char;
    il2cpp_free: fn(Ptr);
    il2cpp_field_get_offset: fn(Ptr) -> usize;
    il2cpp_field_static_get_value: fn(Ptr, Ptr);
    il2cpp_object_new: fn(Ptr) -> Ptr;
    il2cpp_object_get_class: fn(Ptr) -> Ptr;
    il2cpp_string_new_len: fn(*const c_char, u32) -> Ptr;
    il2cpp_array_new: fn(Ptr, usize) -> Ptr;
    // Il2CppGCHandle is pointer-sized in this runtime (Unity 6), not a u32.
    il2cpp_gchandle_new: fn(Ptr, bool) -> GcHandle;
    il2cpp_gchandle_free: fn(GcHandle);
    il2cpp_runtime_invoke: fn(Ptr, Ptr, *mut Ptr, *mut Ptr) -> Ptr;
    il2cpp_type_get_object: fn(Ptr) -> Ptr;
    il2cpp_class_get_method_from_name: fn(Ptr, *const c_char, i32) -> Ptr;
    il2cpp_class_get_namespace: fn(Ptr) -> *const c_char;
    il2cpp_class_get_parent: fn(Ptr) -> Ptr;
    il2cpp_class_get_fields: fn(Ptr, *mut Ptr) -> Ptr;
    il2cpp_class_value_size: fn(Ptr, *mut u32) -> i32;
    il2cpp_field_get_name: fn(Ptr) -> *const c_char;
    il2cpp_field_get_type: fn(Ptr) -> Ptr;
    il2cpp_field_get_flags: fn(Ptr) -> i32;
    il2cpp_method_get_return_type: fn(Ptr) -> Ptr;
    il2cpp_object_get_virtual_method: fn(Ptr, Ptr) -> Ptr;
}

static mut API: Option<Api> = None;

pub fn api() -> &'static Api {
    unsafe { (*core::ptr::addr_of!(API)).as_ref().expect("IL2CPP API is not loaded") }
}

/// Loads the IL2CPP exports once libil2cpp.so is present in the process.
pub fn load() -> bool {
    unsafe {
        if (*core::ptr::addr_of!(API)).is_some() {
            return true;
        }
        let handle = sys::dlopen(b"libil2cpp.so\0".as_ptr() as *const c_char, sys::RTLD_NOW | sys::RTLD_NOLOAD);
        if handle.is_null() {
            return false;
        }
        match Api::load(handle) {
            Some(api) => {
                API = Some(api);
                true
            }
            None => false,
        }
    }
}

fn cstr(text: &str) -> Vec<u8> {
    let mut bytes = Vec::with_capacity(text.len() + 1);
    bytes.extend_from_slice(text.as_bytes());
    bytes.push(0);
    bytes
}

unsafe fn to_string(text: *const c_char) -> String {
    if text.is_null() {
        return String::new();
    }
    String::from(CStr::from_ptr(text).to_str().unwrap_or(""))
}

pub fn domain() -> Ptr {
    unsafe { (api().il2cpp_domain_get)() }
}

pub fn attach_current_thread() {
    unsafe {
        (api().il2cpp_thread_attach)(domain());
    }
}

/// Finds an assembly image by name, without the ".dll" suffix.
pub fn image(name: &str) -> Option<Ptr> {
    unsafe {
        let mut count = 0usize;
        let assemblies = (api().il2cpp_domain_get_assemblies)(domain(), &mut count);
        if assemblies.is_null() {
            return None;
        }
        for index in 0..count {
            let image = (api().il2cpp_assembly_get_image)(*assemblies.add(index));
            let image_name = to_string((api().il2cpp_image_get_name)(image));
            if image_name == name || image_name.strip_suffix(".dll") == Some(name) {
                return Some(image);
            }
        }
        None
    }
}

/// Finds a class by full name in any loaded assembly (see [`class`]).
pub fn class_any(full_name: &str) -> Option<Ptr> {
    unsafe {
        let mut count = 0usize;
        let assemblies = (api().il2cpp_domain_get_assemblies)(domain(), &mut count);
        if assemblies.is_null() {
            return None;
        }
        for index in 0..count {
            let image = (api().il2cpp_assembly_get_image)(*assemblies.add(index));
            let name = to_string((api().il2cpp_image_get_name)(image));
            if let Some(klass) = class(&name, full_name) {
                return Some(klass);
            }
        }
        None
    }
}

/// Completes a class's runtime setup (its method table among others), as
/// its first use by the game would. `il2cpp_runtime_class_init` only runs
/// static constructors; a method lookup by name sets the class up first.
/// The class must have no static constructor of consequence: none runs
/// here.
pub fn setup_class(klass: Ptr) {
    unsafe {
        (api().il2cpp_class_get_method_from_name)(klass, b"<ptcgp setup>\0".as_ptr() as *const c_char, -1);
    }
}

/// Finds a class by assembly and full name. Nested types use '/' as in
/// "Namespace.Outer/Inner".
pub fn class(assembly: &str, full_name: &str) -> Option<Ptr> {
    let image = image(assembly)?;
    let (outer, nested) = match full_name.split_once('/') {
        Some((outer, nested)) => (outer, Some(nested)),
        None => (full_name, None),
    };
    let (namespace, name) = match outer.rfind('.') {
        Some(index) => (&outer[..index], &outer[index + 1..]),
        None => ("", outer),
    };
    let namespace = cstr(namespace);
    let name = cstr(name);
    unsafe {
        let mut klass = (api().il2cpp_class_from_name)(image, namespace.as_ptr() as *const c_char, name.as_ptr() as *const c_char);
        if klass.is_null() {
            return None;
        }
        if let Some(nested) = nested {
            let mut iter: Ptr = null_mut();
            let mut found = null_mut();
            loop {
                let candidate = (api().il2cpp_class_get_nested_types)(klass, &mut iter);
                if candidate.is_null() {
                    break;
                }
                if to_string((api().il2cpp_class_get_name)(candidate)) == nested {
                    found = candidate;
                    break;
                }
            }
            if found.is_null() {
                return None;
            }
            klass = found;
        }
        (api().il2cpp_runtime_class_init)(klass);
        Some(klass)
    }
}

pub fn class_name(klass: Ptr) -> String {
    unsafe { to_string((api().il2cpp_class_get_name)(klass)) }
}

pub fn object_class(object: Ptr) -> Ptr {
    unsafe { (api().il2cpp_object_get_class)(object) }
}

pub fn type_name(kind: Ptr) -> String {
    unsafe {
        let raw = (api().il2cpp_type_get_name)(kind);
        let name = to_string(raw);
        (api().il2cpp_free)(raw as Ptr);
        name
    }
}

/// Finds a method by name, parameter count and, optionally, the full type
/// names of its parameters (prefix match, so "Lettuce.BattleEngine.Game"
/// matches only that type while "System.Byte[]" stays exact).
pub fn method(klass: Ptr, name: &str, params: &[&str]) -> Option<Method> {
    method_with_count(klass, name, params.len(), params)
}

pub fn method_with_count(klass: Ptr, name: &str, count: usize, params: &[&str]) -> Option<Method> {
    unsafe {
        let mut iter: Ptr = null_mut();
        loop {
            let info = (api().il2cpp_class_get_methods)(klass, &mut iter);
            if info.is_null() {
                return None;
            }
            if to_string((api().il2cpp_method_get_name)(info)) != name {
                continue;
            }
            if (api().il2cpp_method_get_param_count)(info) as usize != count {
                continue;
            }
            let matches = params.iter().enumerate().all(|(index, expected)| {
                expected.is_empty() || type_name((api().il2cpp_method_get_param)(info, index as u32)) == *expected
            });
            if matches {
                return Some(Method { info });
            }
        }
    }
}

/// Finds a method by name and parameter count in a class or its parents.
pub fn method_in_hierarchy(klass: Ptr, name: &str, count: i32) -> Option<Method> {
    let name = cstr(name);
    let info = unsafe { (api().il2cpp_class_get_method_from_name)(klass, name.as_ptr() as *const c_char, count) };
    if info.is_null() {
        None
    } else {
        Some(Method { info })
    }
}

/// Finds a method whose name ends with `suffix` (explicit interface
/// implementations are named after their interface), in a class or its
/// parents.
pub fn method_ending(klass: Ptr, suffix: &str, count: usize) -> Option<Method> {
    let mut current = klass;
    while !current.is_null() {
        unsafe {
            let mut iter: Ptr = null_mut();
            loop {
                let info = (api().il2cpp_class_get_methods)(current, &mut iter);
                if info.is_null() {
                    break;
                }
                if to_string((api().il2cpp_method_get_name)(info)).ends_with(suffix)
                    && (api().il2cpp_method_get_param_count)(info) as usize == count
                {
                    return Some(Method { info });
                }
            }
            current = (api().il2cpp_class_get_parent)(current);
        }
    }
    None
}

/// The concrete implementation of a virtual or interface method for an object.
pub fn virtual_method(object: Ptr, method: Method) -> Option<Method> {
    let info = unsafe { (api().il2cpp_object_get_virtual_method)(object, method.info) };
    if info.is_null() {
        None
    } else {
        Some(Method { info })
    }
}

/// The class of a method's return type.
pub fn return_class(method: Method) -> Ptr {
    unsafe { (api().il2cpp_class_from_type)((api().il2cpp_method_get_return_type)(method.info)) }
}

/// The class of a method parameter's type.
pub fn param_class(method: Method, index: u32) -> Ptr {
    unsafe { (api().il2cpp_class_from_type)((api().il2cpp_method_get_param)(method.info, index)) }
}

/// The full type name of a method parameter.
pub fn param_type_name(method: Method, index: u32) -> String {
    unsafe { type_name((api().il2cpp_method_get_param)(method.info, index)) }
}

/// The size of a value type's data (without object header).
pub fn value_size(klass: Ptr) -> usize {
    let mut align = 0u32;
    unsafe { (api().il2cpp_class_value_size)(klass, &mut align) as usize }
}

/// The offset of the first instance field (here or in a parent) whose type
/// name ends with `suffix`.
pub fn field_of_type(klass: Ptr, suffix: &str) -> Option<usize> {
    const STATIC: i32 = 0x10;
    let mut current = klass;
    while !current.is_null() {
        unsafe {
            let mut iter: Ptr = null_mut();
            loop {
                let field = (api().il2cpp_class_get_fields)(current, &mut iter);
                if field.is_null() {
                    break;
                }
                if (api().il2cpp_field_get_flags)(field) & STATIC != 0 {
                    continue;
                }
                if type_name((api().il2cpp_field_get_type)(field)).ends_with(suffix) {
                    return Some((api().il2cpp_field_get_offset)(field));
                }
            }
            current = (api().il2cpp_class_get_parent)(current);
        }
    }
    None
}

/// The namespace-qualified name of a class.
pub fn class_full_name(klass: Ptr) -> String {
    let namespace = unsafe { to_string((api().il2cpp_class_get_namespace)(klass)) };
    let name = class_name(klass);
    if namespace.is_empty() {
        name
    } else {
        alloc::format!("{}.{}", namespace, name)
    }
}

/// Reads a managed string (UTF-16 after a 32-bit length).
pub fn read_string(string: Ptr) -> String {
    if string.is_null() {
        return String::new();
    }
    unsafe {
        let length = *((string as usize + 0x10) as *const i32);
        let chars = core::slice::from_raw_parts((string as usize + 0x14) as *const u16, length.max(0) as usize);
        char::decode_utf16(chars.iter().copied()).map(|c| c.unwrap_or('\u{fffd}')).collect()
    }
}

/// The value of an enum constant (a literal static field).
pub fn enum_value(klass: Ptr, name: &str) -> Option<i32> {
    let name = cstr(name);
    unsafe {
        let field = (api().il2cpp_class_get_field_from_name)(klass, name.as_ptr() as *const c_char);
        if field.is_null() {
            return None;
        }
        let mut value: i64 = 0;
        (api().il2cpp_field_static_get_value)(field, &mut value as *mut i64 as Ptr);
        Some(value as i32)
    }
}

#[derive(Clone, Copy)]
pub struct Method {
    pub info: Ptr,
}

impl Method {
    /// The compiled code address (MethodInfo::methodPointer).
    pub fn code(&self) -> Ptr {
        unsafe { *(self.info as *const Ptr) }
    }
}

/// Reinterprets a method's code pointer as a typed function. The caller picks
/// the IL2CPP signature, including the trailing MethodInfo*.
#[macro_export]
macro_rules! call {
    ($method:expr, fn($($ty:ty),*) -> $ret:ty, $($arg:expr),*) => {{
        let method: $crate::il2cpp::Method = $method;
        let function: unsafe extern "C" fn($($ty,)* $crate::il2cpp::Ptr) -> $ret = core::mem::transmute(method.code());
        function($($arg,)* method.info)
    }};
}

pub fn field_offset(klass: Ptr, name: &str) -> Option<usize> {
    let name = cstr(name);
    unsafe {
        let field = (api().il2cpp_class_get_field_from_name)(klass, name.as_ptr() as *const c_char);
        if field.is_null() {
            None
        } else {
            Some((api().il2cpp_field_get_offset)(field))
        }
    }
}

/// A static field's description, or null when the class has none so named.
pub fn static_field_info(klass: Ptr, name: &str) -> Ptr {
    let name = cstr(name);
    unsafe { (api().il2cpp_class_get_field_from_name)(klass, name.as_ptr() as *const c_char) }
}

/// The value of a static reference field from `static_field_info`.
pub fn static_value(field: Ptr) -> Ptr {
    let mut value: Ptr = null_mut();
    unsafe { (api().il2cpp_field_static_get_value)(field, &mut value as *mut Ptr as Ptr) };
    value
}

pub fn static_field(klass: Ptr, name: &str) -> Option<Ptr> {
    let name = cstr(name);
    unsafe {
        let field = (api().il2cpp_class_get_field_from_name)(klass, name.as_ptr() as *const c_char);
        if field.is_null() {
            return None;
        }
        let mut value: Ptr = null_mut();
        (api().il2cpp_field_static_get_value)(field, &mut value as *mut Ptr as Ptr);
        Some(value)
    }
}

pub fn new_object(klass: Ptr) -> Ptr {
    unsafe { (api().il2cpp_object_new)(klass) }
}

pub fn new_string(text: &str) -> Ptr {
    unsafe { (api().il2cpp_string_new_len)(text.as_ptr() as *const c_char, text.len() as u32) }
}

pub fn new_array(element: Ptr, length: usize) -> Ptr {
    unsafe { (api().il2cpp_array_new)(element, length) }
}

pub fn element_size(element: Ptr) -> usize {
    unsafe { (api().il2cpp_class_array_element_size)(element) as usize }
}

pub fn array_length(array: Ptr) -> usize {
    if array.is_null() {
        return 0;
    }
    unsafe { *((array as usize + ARRAY_LENGTH) as *const usize) }
}

pub fn array_object(array: Ptr, index: usize) -> Ptr {
    unsafe { *((array as usize + ARRAY_DATA + index * 8) as *const Ptr) }
}

pub fn set_array_object(array: Ptr, index: usize, value: Ptr) {
    unsafe { *((array as usize + ARRAY_DATA + index * 8) as *mut Ptr) = value }
}

pub fn byte_array(element_class: Ptr, bytes: &[u8]) -> Ptr {
    let array = new_array(element_class, bytes.len());
    unsafe { core::ptr::copy_nonoverlapping(bytes.as_ptr(), (array as usize + ARRAY_DATA) as *mut u8, bytes.len()) };
    array
}

pub fn byte_array_data(array: Ptr) -> Vec<u8> {
    let length = array_length(array);
    let mut out = Vec::with_capacity(length);
    if length > 0 {
        unsafe { out.extend_from_slice(core::slice::from_raw_parts((array as usize + ARRAY_DATA) as *const u8, length)) };
    }
    out
}

pub unsafe fn read<T: Copy>(base: Ptr, offset: usize) -> T {
    *((base as usize + offset) as *const T)
}

pub unsafe fn write<T>(base: Ptr, offset: usize, value: T) {
    *((base as usize + offset) as *mut T) = value
}

/// Calls a method through il2cpp_runtime_invoke, which catches managed
/// exceptions instead of unwinding through this library. Reference-type
/// arguments are passed as the object pointer; value types as a pointer to
/// their data. A value-type result comes back boxed.
pub fn invoke(method: Method, this: Ptr, args: &mut [Ptr]) -> Result<Ptr, String> {
    unsafe {
        let mut exception: Ptr = null_mut();
        let params = if args.is_empty() { null_mut() } else { args.as_mut_ptr() };
        let result = (api().il2cpp_runtime_invoke)(method.info, this, params, &mut exception);
        if exception.is_null() {
            Ok(result)
        } else {
            let mut text = alloc::format!("{} in {}", class_name(object_class(exception)), to_string((api().il2cpp_method_get_name)(method.info)));
            if let Some(details) = describe_exception(exception) {
                text.push_str(": ");
                text.push_str(&details);
            }
            Err(text)
        }
    }
}

/// The message and stack of a managed exception, when the runtime can
/// format them (optional exports: their absence changes nothing else).
fn describe_exception(exception: Ptr) -> Option<String> {
    type Format = unsafe extern "C" fn(Ptr, *mut c_char, i32);
    unsafe {
        let handle = sys::dlopen(b"libil2cpp.so\0".as_ptr() as *const c_char, sys::RTLD_NOW | sys::RTLD_NOLOAD);
        if handle.is_null() {
            return None;
        }
        let mut out = String::new();
        for name in [&b"il2cpp_format_exception\0"[..], &b"il2cpp_format_stack_trace\0"[..]] {
            let symbol = sys::dlsym(handle, name.as_ptr() as *const c_char);
            if symbol.is_null() {
                continue;
            }
            let format = core::mem::transmute::<Ptr, Format>(symbol);
            let mut buffer = [0u8; 1024];
            format(exception, buffer.as_mut_ptr() as *mut c_char, buffer.len() as i32);
            let end = buffer.iter().position(|b| *b == 0).unwrap_or(buffer.len());
            let part = core::str::from_utf8(&buffer[..end]).unwrap_or("").trim();
            if !part.is_empty() {
                if !out.is_empty() {
                    out.push_str(" | ");
                }
                out.push_str(&part.replace('\n', " | "));
            }
        }
        // The managed stack trace, when the runtime keeps one.
        let info = (api().il2cpp_class_get_method_from_name)(object_class(exception), b"get_StackTrace\0".as_ptr() as *const c_char, 0);
        if !info.is_null() {
            let mut inner: Ptr = null_mut();
            let trace = (api().il2cpp_runtime_invoke)(info, exception, null_mut(), &mut inner);
            if inner.is_null() && !trace.is_null() {
                let trace = read_string(trace);
                if !trace.trim().is_empty() {
                    out.push_str(" | stack: ");
                    out.push_str(&trace.trim().replace('\n', " | "));
                }
            }
        }
        (!out.is_empty()).then_some(out)
    }
}

/// Unboxed data of a boxed value type.
pub fn unbox(object: Ptr) -> Ptr {
    (object as usize + OBJECT_HEADER) as Ptr
}

pub fn type_object(klass: Ptr) -> Ptr {
    unsafe { (api().il2cpp_type_get_object)((api().il2cpp_class_get_type)(klass)) }
}

/// A GC handle: pointer-sized, like Il2CppGCHandle. Truncating it to 32 bits
/// made il2cpp_gchandle_free fault when a battle was closed.
pub type GcHandle = usize;

/// Keeps an object alive and unmoved until the handle is freed.
pub fn pin(object: Ptr) -> GcHandle {
    unsafe { (api().il2cpp_gchandle_new)(object, true) }
}

pub fn unpin(handle: GcHandle) {
    if handle != 0 {
        unsafe { (api().il2cpp_gchandle_free)(handle) }
    }
}
