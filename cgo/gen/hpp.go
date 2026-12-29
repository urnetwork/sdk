// emits include/urnetwork_sdk.hpp: a header-only c++17 wrapper over the c abi.
//
//   - raii: behavioral handles release on destruct (Sub also closes)
//   - data types are real structs with nlohmann-json to_json/from_json
//   - callbacks are std::function, trampolined through user_data
//   - functions with a go error throw urnet::Error
//
// requires nlohmann/json (header-only; brew install nlohmann-json).
package main

import (
	"fmt"
	"go/types"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var cppReserved = map[string]bool{
	"alignas": true, "alignof": true, "auto": true, "bool": true, "break": true,
	"case": true, "catch": true, "char": true, "class": true, "const": true,
	"continue": true, "default": true, "delete": true, "do": true, "double": true,
	"else": true, "enum": true, "explicit": true, "export": true, "extern": true,
	"false": true, "float": true, "for": true, "friend": true, "goto": true,
	"if": true, "inline": true, "int": true, "long": true, "namespace": true,
	"new": true, "nullptr": true, "operator": true, "private": true, "protected": true,
	"public": true, "register": true, "return": true, "short": true, "signed": true,
	"sizeof": true, "static": true, "struct": true, "switch": true, "template": true,
	"this": true, "throw": true, "true": true, "try": true, "typedef": true,
	"typeid": true, "typename": true, "union": true, "unsigned": true, "using": true,
	"virtual": true, "void": true, "volatile": true, "while": true,
}

func cppName(name string) string {
	if cppReserved[name] {
		return name + "_"
	}
	return name
}

func lowerCamel(name string) string {
	if name == "" {
		return name
	}
	return cppName(strings.ToLower(name[:1]) + name[1:])
}

// hand-written class members (see exports_manual.go); keep in sync
var hppExtraClassDecls = map[string]string{
	"DeviceLocal": `	/* stable provider identity across process starts */
	std::vector<uint8_t> getClientKeySeed() const;
	std::vector<uint8_t> getProvideTlsCertificatePem() const;
	std::vector<uint8_t> getProvideTlsPrivateKeyPem() const;
	std::vector<uint8_t> getExtenderKeySeed() const;
	/* the raw public Ed25519 identity key (the identity key screens) */
	std::vector<uint8_t> getPublicIdentityKey() const;
	/* starts the device's hotspot proxy, which lives as long as the device:
	 * once, right after the device is made and before setRpcServer */
	void startHotspotProxy() const;
`,
	"DeviceRemote": `	/* the raw public Ed25519 identity key (the identity key screens) */
	std::vector<uint8_t> getPublicIdentityKey() const;
`,
	"DeviceLocalKeyMaterial": `	std::vector<uint8_t> getClientKeySeed() const;
	std::vector<uint8_t> getProvideTlsCertificatePem() const;
	std::vector<uint8_t> getProvideTlsPrivateKeyPem() const;
	std::vector<uint8_t> getExtenderKeySeed() const;
`,
	"PacketBatch": `	/* one borrowed packet copied into c++-owned storage */
	std::vector<uint8_t> get(int64_t index) const;
`,
	"PostQuantumIdentityViewController": `	/* the identicon png of publicKey at size pixels, rendered by the
	 * controller off the caller's thread: empty until rendered. The first ask
	 * queues the render, and the listener is told once it is ready. */
	std::vector<uint8_t> getIdenticonPng(const std::vector<uint8_t>& publicKey, int32_t size) const;
`,
}

const hppExtraDefinitions = `/* ----- hand-written wrappers (buffer-out c functions) ----- */

namespace detail {
template <typename F>
inline std::vector<uint8_t> bufferOut(F f) {
	int32_t len = 0;
	f(nullptr, &len);
	if (len <= 0) {
		return {};
	}
	std::vector<uint8_t> out((size_t)len);
	if (!f(out.data(), &len)) {
		return {};
	}
	out.resize((size_t)len);
	return out;
}
} // namespace detail

inline std::vector<uint8_t> DeviceLocal::getClientKeySeed() const {
	return detail::bufferOut([h = handle()](uint8_t* out, int32_t* len) { return urnet_device_local_get_client_key_seed(h, out, len); });
}
inline std::vector<uint8_t> DeviceLocal::getProvideTlsCertificatePem() const {
	return detail::bufferOut([h = handle()](uint8_t* out, int32_t* len) { return urnet_device_local_get_provide_tls_certificate_pem(h, out, len); });
}
inline std::vector<uint8_t> DeviceLocal::getProvideTlsPrivateKeyPem() const {
	return detail::bufferOut([h = handle()](uint8_t* out, int32_t* len) { return urnet_device_local_get_provide_tls_private_key_pem(h, out, len); });
}
inline std::vector<uint8_t> DeviceLocal::getExtenderKeySeed() const {
	return detail::bufferOut([h = handle()](uint8_t* out, int32_t* len) { return urnet_device_local_get_extender_key_seed(h, out, len); });
}
inline std::vector<uint8_t> DeviceLocalKeyMaterial::getClientKeySeed() const {
	return detail::bufferOut([h = handle()](uint8_t* out, int32_t* len) { return urnet_device_local_key_material_get_client_key_seed(h, out, len); });
}
inline std::vector<uint8_t> DeviceLocalKeyMaterial::getProvideTlsCertificatePem() const {
	return detail::bufferOut([h = handle()](uint8_t* out, int32_t* len) { return urnet_device_local_key_material_get_provide_tls_certificate_pem(h, out, len); });
}
inline std::vector<uint8_t> DeviceLocalKeyMaterial::getProvideTlsPrivateKeyPem() const {
	return detail::bufferOut([h = handle()](uint8_t* out, int32_t* len) { return urnet_device_local_key_material_get_provide_tls_private_key_pem(h, out, len); });
}
inline std::vector<uint8_t> DeviceLocalKeyMaterial::getExtenderKeySeed() const {
	return detail::bufferOut([h = handle()](uint8_t* out, int32_t* len) { return urnet_device_local_key_material_get_extender_key_seed(h, out, len); });
}
inline std::vector<uint8_t> DeviceLocal::getPublicIdentityKey() const {
	return detail::bufferOut([h = handle()](uint8_t* out, int32_t* len) { return urnet_device_get_public_identity_key(h, out, len); });
}
inline std::vector<uint8_t> DeviceRemote::getPublicIdentityKey() const {
	return detail::bufferOut([h = handle()](uint8_t* out, int32_t* len) { return urnet_device_get_public_identity_key(h, out, len); });
}
inline std::vector<uint8_t> PacketBatch::get(int64_t index) const {
	return detail::bufferOut([h = handle(), index](uint8_t* out, int32_t* len) { return urnet_packet_batch_get(h, index, out, len); });
}
inline std::vector<uint8_t> PostQuantumIdentityViewController::getIdenticonPng(const std::vector<uint8_t>& publicKey, int32_t size) const {
	return detail::bufferOut([h = handle(), &publicKey, size](uint8_t* out, int32_t* len) { return urnet_post_quantum_identity_view_controller_get_identicon_png(h, publicKey.data(), (int32_t)publicKey.size(), size, out, len); });
}

inline void DeviceLocal::startHotspotProxy() const {
	urnet_device_local_start_hotspot_proxy(handle());
}

/* the canonical identicon png for arbitrary input bytes (identity keys):
 * deterministic and byte-identical on every platform for the same input */
inline std::vector<uint8_t> renderIdenticonPng(const std::vector<uint8_t>& input, int32_t size) {
	char* err = nullptr;
	int32_t len = 0;
	urnet_render_identicon_png(input.data(), (int32_t)input.size(), size, nullptr, &len, &err);
	if (err) {
		detail::throwError(err);
	}
	std::vector<uint8_t> out((size_t)len);
	if (0 < len) {
		if (!urnet_render_identicon_png(input.data(), (int32_t)input.size(), size, out.data(), &len, &err)) {
			detail::throwError(err);
		}
	}
	out.resize((size_t)len);
	return out;
}

/* decode a base58 string; std::nullopt when invalid */
inline std::optional<std::vector<uint8_t>> decodeBase58(const std::string& s) {
	int32_t len = 0;
	urnet_decode_base58(s.c_str(), nullptr, &len);
	if (len <= 0) {
		return std::nullopt;
	}
	std::vector<uint8_t> out((size_t)len);
	if (!urnet_decode_base58(s.c_str(), out.data(), &len)) {
		return std::nullopt;
	}
	out.resize((size_t)len);
	return out;
}

inline std::vector<uint8_t> decryptData(const std::string& encryptedDataBase58, const std::string& nonceBase58, const std::string& sharedSecretBase58) {
	char* err = nullptr;
	int32_t len = 0;
	urnet_decrypt_data(encryptedDataBase58.c_str(), nonceBase58.c_str(), sharedSecretBase58.c_str(), nullptr, &len, &err);
	if (err) {
		detail::throwError(err);
	}
	std::vector<uint8_t> out((size_t)len);
	if (0 < len) {
		if (!urnet_decrypt_data(encryptedDataBase58.c_str(), nonceBase58.c_str(), sharedSecretBase58.c_str(), out.data(), &len, &err)) {
			detail::throwError(err);
		}
	}
	out.resize((size_t)len);
	return out;
}

inline std::vector<uint8_t> generateSharedSecret(const std::vector<uint8_t>& privateKey, const std::vector<uint8_t>& publicKey) {
	char* err = nullptr;
	int32_t len = 0;
	urnet_generate_shared_secret(privateKey.data(), (int32_t)privateKey.size(), publicKey.data(), (int32_t)publicKey.size(), nullptr, &len, &err);
	if (err) {
		detail::throwError(err);
	}
	std::vector<uint8_t> out((size_t)len);
	if (0 < len) {
		if (!urnet_generate_shared_secret(privateKey.data(), (int32_t)privateKey.size(), publicKey.data(), (int32_t)publicKey.size(), out.data(), &len, &err)) {
			detail::throwError(err);
		}
	}
	out.resize((size_t)len);
	return out;
}

`

const hppPrelude = `/* Code generated by gen/gen.go. DO NOT EDIT.
 *
 * URnetwork SDK c++17 wrapper over the c abi (urnetwork_sdk.h).
 * Header-only. Requires nlohmann/json on the include path.
 *
 * - behavioral objects are raii handle wrappers: the handle is released on
 *   destruction. destruction does not close/stop the underlying object except
 *   Sub, which closes (unsubscribes) on destruction like a scoped connection.
 * - data types are structs that serialize with nlohmann-json.
 * - callbacks are std::function and may fire on arbitrary threads; marshal to
 *   your ui thread. do not destroy state captured by a listener while a
 *   callback may be in flight.
 * - functions that can fail throw urnet::Error.
 * - a callback with an error parameter runs for every answer: one that does
 *   not decode into its c++ type arrives as that error, without the value.
 * - an error parameter (apiErrorKindFor) takes a callback's error, or an
 *   urnet::Error's what(), as it was handed out: the sdk reads the error it
 *   handed out under that text. Classify an error in its callback, on the
 *   sdk's thread, and carry the kind rather than the text: the sdk keeps the
 *   256 most recent errors that have a kind or a wait (any other error is
 *   "failed" either way), and only those this process handed out.
 * - a std::string result marked "error id" is empty on success, else the id
 *   of the refusal, or ErrorIdInternal when the call could not run.
 */
#ifndef URNETWORK_SDK_HPP
#define URNETWORK_SDK_HPP

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <functional>
#include <limits>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <stdexcept>
#include <string>
#include <utility>
#include <vector>

#include <nlohmann/json.hpp>

#include "urnetwork_sdk.h"

namespace urnet {

class Error : public std::runtime_error {
public:
	using std::runtime_error::runtime_error;
};

namespace detail {

/* take ownership of a returned char*, freeing it */
// dupCString copies a c++ string into a buffer GO takes ownership of. A
// callback that returns a string hands the pointer across the c abi and go
// frees it with urnet_free_string, the library's own free(), so the library
// must allocate it too (urnet_copy_string). std::malloc here is the host's
// c runtime, which need not be the library's: freeing its block on the
// library's heap corrupts both (windows/urnetwork#17).
inline char* dupCString(const std::string& s) {
	return urnet_copy_string(s.c_str());
}

inline std::string takeString(char* s) {
	if (!s) {
		return {};
	}
	std::string r(s);
	urnet_free_string(s);
	return r;
}

inline std::optional<std::string> takeStringOpt(char* s) {
	if (!s) {
		return std::nullopt;
	}
	std::string r(s);
	urnet_free_string(s);
	return r;
}

[[noreturn]] inline void throwError(char* err) {
	std::string m = err ? takeString(err) : std::string("urnet: unknown error");
	throw Error(m);
}

template <typename T>
inline T parseJson(const char* s) {
	try {
		nlohmann::json j = nlohmann::json::parse(s);
		/* Go marshals a nil slice as the document null. A container asked
		   to convert from null should be empty, not an exception:
		   get<std::vector<T>>() throws type_error.302, out of an ordinary
		   non-throwing-looking getter. Structs are already null-tolerant
		   (their generated from_json returns early on a non-object), so this
		   closes the last hole. The go side no longer emits null for an
		   empty list, but this stays as the boundary guard: it costs one
		   branch and it covers every future producer of a null document,
		   not just the one that was fixed. */
		if (j.is_null()) {
			return T{};
		}
		return j.template get<T>();
	} catch (const std::exception& e) {
		throw Error(std::string("urnet: json: ") + e.what());
	}
}

/* the error of an answer that arrived and does not decode here. The library
   hands it out, so apiErrorKindFor reads what it is: the call may have taken
   effect (ApiErrorKindOutcomeUnknown), and is not simply made again */
inline std::string unreadableAnswer(const std::exception& e) {
	char* err = urnet_unreadable_answer_error(e.what());
	return err ? takeString(err) : std::string(e.what());
}

/* decode the result of a call that can fail. One that does not decode is
   thrown as the call's error. */
template <typename T>
inline T parseResult(const char* s) {
	try {
		return parseJson<T>(s);
	} catch (const std::exception& e) {
		throw Error(unreadableAnswer(e));
	}
}

/* decode a callback's json argument into value. One that does not decode is
   the call's error: the callback still runs, with that error in place of the
   value, so a host never waits for an answer that has arrived. */
template <typename T, typename V>
inline void parseAnswer(const char* s, V& value, std::optional<std::string>& err) {
	if (!s) {
		return;
	}
	try {
		value = parseJson<T>(s);
	} catch (const std::exception& e) {
		if (!err) {
			err = unreadableAnswer(e);
		}
	}
}

/* a list that crosses as an object keyed by one field of its elements (gen
   ownJsonShapes): a member's name is its element's value of that field */
template <typename T>
inline void keyedListFromJson(const nlohmann::json& j, const char* key, std::vector<T>& values) {
	values.clear();
	for (const auto& member : j.get_ref<const nlohmann::json::object_t&>()) {
		if (member.second.is_null()) {
			continue;
		}
		nlohmann::json element = member.second;
		element[key] = member.first;
		values.push_back(element.template get<T>());
	}
}

template <typename T>
inline nlohmann::json keyedListToJson(const std::vector<T>& values, const char* key) {
	nlohmann::json j = nlohmann::json::object();
	for (const auto& value : values) {
		nlohmann::json element = value;
		const std::string name = element.at(key).template get<std::string>();
		j[name] = std::move(element);
	}
	return j;
}

/* keep a callback a free function hands the library for the rest of the
   process. A free function that takes one is a process-wide setter: the
   library may call the callback from any thread at any time after, and a
   later set may replace it while a call to it is still running, so it is
   never freed. Each set retains one; setters are called once or rarely. */
inline void retainForProcess(std::shared_ptr<void> p) {
	static std::mutex* lock = new std::mutex();
	static std::vector<std::shared_ptr<void>>* retained = new std::vector<std::shared_ptr<void>>();
	std::lock_guard<std::mutex> guard(*lock);
	retained->push_back(std::move(p));
}

/* move-only owner of a c handle */
class Handle {
public:
	Handle() = default;
	explicit Handle(uint64_t h) : h_(h) {}
	Handle(const Handle&) = delete;
	Handle& operator=(const Handle&) = delete;
	Handle(Handle&& o) noexcept : h_(o.h_), retained_(std::move(o.retained_)) { o.h_ = 0; }
	Handle& operator=(Handle&& o) noexcept {
		if (this != &o) {
			reset();
			h_ = o.h_;
			o.h_ = 0;
			retained_ = std::move(o.retained_);
		}
		return *this;
	}
	~Handle() { reset(); }

	uint64_t handle() const { return h_; }
	explicit operator bool() const { return h_ != 0; }

	/* release the c handle (does not close/stop the underlying object) */
	void reset() {
		if (h_) {
			urnet_release(h_);
			h_ = 0;
		}
		retained_.clear();
	}

	/* keep a callback alive as long as this wrapper */
	void retain(std::shared_ptr<void> p) const { retained_.push_back(std::move(p)); }

protected:
	uint64_t h_ = 0;
	mutable std::vector<std::shared_ptr<void>> retained_;
};

} // namespace detail
`

// Only ProvideSecretKey contains an intentionally raw-byte string. Keep its
// public field unchanged; the alternate field exists solely in this JSON codec.
const hppProvideSecretKeyJson = `namespace detail {

inline bool provideSecretKeyIsUtf8(const std::string& value) {
	std::size_t index = 0;
	while (index < value.size()) {
		const auto first = static_cast<unsigned char>(value[index++]);
		if (first <= 0x7f) { continue; }
		std::size_t continuation = 0;
		unsigned char low = 0x80;
		unsigned char high = 0xbf;
		if (0xc2 <= first && first <= 0xdf) {
			continuation = 1;
		} else if (0xe0 <= first && first <= 0xef) {
			continuation = 2;
			if (first == 0xe0) { low = 0xa0; }
			if (first == 0xed) { high = 0x9f; }
		} else if (0xf0 <= first && first <= 0xf4) {
			continuation = 3;
			if (first == 0xf0) { low = 0x90; }
			if (first == 0xf4) { high = 0x8f; }
		} else {
			return false;
		}
		if (value.size() - index < continuation) { return false; }
		const auto second = static_cast<unsigned char>(value[index++]);
		if (second < low || high < second) { return false; }
		for (std::size_t remaining = 1; remaining < continuation; remaining += 1) {
			const auto next = static_cast<unsigned char>(value[index++]);
			if (next < 0x80 || 0xbf < next) { return false; }
		}
	}
	return true;
}

inline std::string encodeProvideSecretKeyBase64(const std::string& value) {
	static constexpr char alphabet[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
	std::string encoded;
	std::size_t index = 0;
	while (index < value.size()) {
		uint32_t bits = static_cast<unsigned char>(value[index++]) << 16;
		const bool hasSecond = index < value.size();
		if (hasSecond) { bits |= static_cast<unsigned char>(value[index++]) << 8; }
		const bool hasThird = index < value.size();
		if (hasThird) { bits |= static_cast<unsigned char>(value[index++]); }
		encoded.push_back(alphabet[(bits >> 18) & 63]);
		encoded.push_back(alphabet[(bits >> 12) & 63]);
		encoded.push_back(hasSecond ? alphabet[(bits >> 6) & 63] : '=');
		encoded.push_back(hasThird ? alphabet[bits & 63] : '=');
	}
	return encoded;
}

inline int provideSecretKeyBase64Digit(char value) {
	if ('A' <= value && value <= 'Z') { return value - 'A'; }
	if ('a' <= value && value <= 'z') { return value - 'a' + 26; }
	if ('0' <= value && value <= '9') { return value - '0' + 52; }
	if (value == '+') { return 62; }
	if (value == '/') { return 63; }
	return -1;
}

inline std::string decodeProvideSecretKeyBase64(const std::string& value) {
	if (value.size() % 4 != 0) { throw Error("decode provide secret key"); }
	std::string decoded;
	for (std::size_t index = 0; index < value.size(); index += 4) {
		const int first = provideSecretKeyBase64Digit(value[index]);
		const int second = provideSecretKeyBase64Digit(value[index + 1]);
		if (first < 0 || second < 0) { throw Error("decode provide secret key"); }
		const bool final = index + 4 == value.size();
		if (value[index + 2] == '=') {
			if (!final || value[index + 3] != '=' || (second & 15) != 0) {
				throw Error("decode provide secret key");
			}
			decoded.push_back(static_cast<char>((first << 2) | (second >> 4)));
			continue;
		}
		const int third = provideSecretKeyBase64Digit(value[index + 2]);
		if (third < 0) { throw Error("decode provide secret key"); }
		decoded.push_back(static_cast<char>((first << 2) | (second >> 4)));
		decoded.push_back(static_cast<char>(((second << 4) | (third >> 2)) & 0xff));
		if (value[index + 3] == '=') {
			if (!final || (third & 3) != 0) { throw Error("decode provide secret key"); }
			continue;
		}
		const int fourth = provideSecretKeyBase64Digit(value[index + 3]);
		if (fourth < 0) { throw Error("decode provide secret key"); }
		decoded.push_back(static_cast<char>(((third << 6) | fourth) & 0xff));
	}
	return decoded;
}

} // namespace detail

inline void to_json(nlohmann::json& j, const ProvideSecretKey& v) {
	j = nlohmann::json::object();
	j["provide_mode"] = v.provide_mode;
	if (detail::provideSecretKeyIsUtf8(v.provide_secret_key)) {
		j["provide_secret_key"] = v.provide_secret_key;
	} else {
		j["provide_secret_key_base64"] = detail::encodeProvideSecretKeyBase64(v.provide_secret_key);
	}
}

inline void from_json(const nlohmann::json& j, ProvideSecretKey& v) {
	if (j.is_null()) { return; }
	if (!j.is_object()) { throw Error("decode provide secret key"); }
	try {
		ProvideSecretKey next = v;
		if (auto it = j.find("provide_mode"); it != j.end() && !it->is_null()) {
			if (it->is_number_unsigned()) {
				const auto mode = it->get<uint64_t>();
				if (static_cast<uint64_t>((std::numeric_limits<int64_t>::max)()) < mode) {
					throw Error("decode provide secret key");
				}
				next.provide_mode = static_cast<int64_t>(mode);
			} else if (it->is_number_integer()) {
				next.provide_mode = it->get<int64_t>();
			} else {
				throw Error("decode provide secret key");
			}
		}
		std::string plain;
		if (auto it = j.find("provide_secret_key"); it != j.end() && !it->is_null()) {
			if (!it->is_string()) { throw Error("decode provide secret key"); }
			plain = it->get<std::string>();
			next.provide_secret_key = plain;
		}
		if (auto it = j.find("provide_secret_key_base64"); it != j.end()) {
			if (!it->is_string() || !plain.empty()) { throw Error("decode provide secret key"); }
			next.provide_secret_key = detail::decodeProvideSecretKeyBase64(it->get<std::string>());
		}
		v = std::move(next);
	} catch (const std::exception&) {
		throw Error("decode provide secret key");
	}
}

`

// writeHpp emits include/urnetwork_sdk.hpp from the captured export model
func (g *gen) writeHpp() error {
	var b strings.Builder
	b.WriteString(hppPrelude)
	b.WriteString("\n")

	// ----- constants
	b.WriteString("/* ----- constants ----- */\n\n")
	b.WriteString("/* what a function whose result is an error id answers when the call could not run */\n")
	b.WriteString("inline constexpr const char* ErrorIdInternal = URNET_ERROR_ID_INTERNAL;\n\n")
	if 0 < len(g.constants) {
		sorted := append([]constRecord{}, g.constants...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].goName < sorted[j].goName })
		for _, c := range sorted {
			cppType := "int64_t"
			if strings.HasPrefix(c.literal, `"`) {
				cppType = "const char*"
			} else if strings.ContainsAny(c.literal, ".eE") {
				cppType = "double"
			}
			fmt.Fprintf(&b, "inline constexpr %s %s = %s;\n", cppType, c.goName, c.literal)
		}
		b.WriteString("\n")
	}

	// ----- forward declarations for behavioral classes
	classes := g.hppClasses()
	b.WriteString("/* ----- classes ----- */\n\n")
	for _, class := range classes {
		if !unixOnlySymbols[class] {
			fmt.Fprintf(&b, "class %s;\n", class)
		}
	}
	b.WriteString("#if !defined(_WIN32)\n")
	for _, class := range classes {
		if unixOnlySymbols[class] {
			fmt.Fprintf(&b, "class %s;\n", class)
		}
	}
	b.WriteString("#endif\n\n")

	// ----- data types
	b.WriteString("/* ----- data types (json) ----- */\n\n")
	if err := g.hppDataTypes(&b); err != nil {
		return err
	}

	// ----- callback aliases
	b.WriteString("/* ----- callbacks (fire on arbitrary threads) ----- */\n\n")
	names := make([]string, 0, len(callbackCache))
	for name := range callbackCache {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !callbackCache[name].unixOnly {
			g.hppCallbackAlias(&b, callbackCache[name])
		}
	}
	b.WriteString("#if !defined(_WIN32)\n")
	for _, name := range names {
		if callbackCache[name].unixOnly {
			g.hppCallbackAlias(&b, callbackCache[name])
		}
	}
	b.WriteString("#endif\n\n")

	// ----- class definitions
	classExports := map[string][]*export{}
	var funcExports []*export
	for _, e := range g.exports {
		if e.sig == nil {
			continue
		}
		if e.sig.recvName == "" {
			funcExports = append(funcExports, e)
		} else {
			classExports[e.sig.recvName] = append(classExports[e.sig.recvName], e)
		}
	}
	for _, class := range classes {
		g.hppClassDef(&b, class, classExports[class])
	}

	// ----- trampolines (after classes: they construct wrappers)
	b.WriteString("namespace detail {\n\n")
	for _, name := range names {
		info := callbackCache[name]
		if info.unixOnly {
			b.WriteString("#if !defined(_WIN32)\n")
		}
		g.hppTrampolines(&b, info)
		if info.unixOnly {
			b.WriteString("#endif\n")
		}
	}
	b.WriteString("} // namespace detail\n\n")

	// ----- method definitions
	b.WriteString("/* ----- method definitions ----- */\n\n")
	for _, class := range classes {
		exports := classExports[class]
		if len(exports) == 0 {
			continue
		}
		if unixOnlySymbols[class] {
			b.WriteString("#if !defined(_WIN32)\n")
		}
		for _, e := range exports {
			g.hppCallable(&b, e, class)
		}
		if unixOnlySymbols[class] {
			b.WriteString("#endif\n")
		}
	}

	// ----- free functions
	b.WriteString("/* ----- functions ----- */\n\n")
	b.WriteString("/* the sdk version this library was built from */\ninline std::string version() { return detail::takeString(urnet_version()); }\n")
	b.WriteString("/* number of live handles, for leak checks */\ninline int64_t liveHandleCount() { return urnet_live_handle_count(); }\n\n")
	for _, e := range funcExports {
		if e.unixOnly {
			b.WriteString("#if !defined(_WIN32)\n")
		}
		if e.sig.errorId {
			b.WriteString(errorIdHeaderDoc)
			b.WriteString("\n")
		}
		g.hppCallable(&b, e, "")
		if e.unixOnly {
			b.WriteString("#endif\n")
		}
	}
	b.WriteString("\n")

	b.WriteString(hppExtraDefinitions)
	b.WriteString("} // namespace urnet\n\n#endif /* URNETWORK_SDK_HPP */\n")

	return os.WriteFile("include/urnetwork_sdk.hpp", []byte(b.String()), 0644)
}

// hppClasses returns the behavioral class names in definition order
// (Device and Sub first: DeviceLocal/DeviceRemote derive from Device, and
// listener methods return Sub by value)
func (g *gen) hppClasses() []string {
	var classes []string
	for name := range behavioralTypes {
		classes = append(classes, name)
	}
	sort.Strings(classes)
	sort.SliceStable(classes, func(i, j int) bool {
		rank := func(n string) int {
			switch n {
			case "Sub":
				return 0
			case "Device":
				return 1
			}
			return 2
		}
		return rank(classes[i]) < rank(classes[j])
	})
	return classes
}

func (g *gen) hppClassDef(b *strings.Builder, class string, exports []*export) {
	unix := unixOnlySymbols[class]
	if unix {
		b.WriteString("#if !defined(_WIN32)\n")
	}
	base := "detail::Handle"
	if g.deviceDerived[class] {
		base = "Device"
	}
	final := " final"
	if class == "Device" {
		final = ""
	}
	fmt.Fprintf(b, "class %s%s : public %s {\npublic:\n", class, final, base)
	fmt.Fprintf(b, "\t%s() = default;\n", class)
	fmt.Fprintf(b, "\texplicit %s(uint64_t h) : %s(h) {}\n", class, base)
	if class == "Sub" {
		b.WriteString(`	/* closes (unsubscribes) on destruction, like a scoped connection */
	~Sub() {
		if (h_) {
			urnet_sub_close(h_);
		}
	}
	Sub(Sub&&) = default;
	Sub& operator=(Sub&& o) noexcept {
		if (this != &o && h_) {
			urnet_sub_close(h_);
		}
		detail::Handle::operator=(std::move(o));
		return *this;
	}
`)
	}
	for _, e := range exports {
		if e.sig.errorId {
			fmt.Fprintf(b, "\t%s\n", errorIdHeaderDoc)
		}
		fmt.Fprintf(b, "\t%s;\n", g.hppSignature(e, class, false))
	}
	if extra, ok := hppExtraClassDecls[class]; ok {
		b.WriteString(extra)
	}
	b.WriteString("};\n")
	if unix {
		b.WriteString("#endif\n")
	}
	b.WriteString("\n")
}

// cppJsonType maps a json-crossing type to its c++ representation (without the
// optional wrapper for pointers, which the caller applies)
func (g *gen) cppJsonType(t types.Type) string {
	t = types.Unalias(t)
	switch t := t.(type) {
	case *types.Pointer:
		return g.cppJsonType(t.Elem())
	case *types.Slice:
		if basic, ok := types.Unalias(t.Elem()).(*types.Basic); ok && basic.Kind() == types.Uint8 {
			return "std::string" // base64 in json
		}
		return "std::vector<" + g.cppJsonType(t.Elem()) + ">"
	case *types.Map:
		return "std::map<std::string, " + g.cppJsonType(t.Elem()) + ">"
	case *types.Basic:
		return cppBasic(t)
	case *types.Named:
		name := t.Obj().Name()
		if t.Obj().Pkg() != nil && t.Obj().Pkg().Path() == sdkPath {
			switch name {
			case "Id", "Time":
				return "std::string"
			}
			if behavioralTypes[name] {
				// behavioral objects have no meaningful json shape
				return "nlohmann::json"
			}
			if _, ok := t.Underlying().(*types.Struct); ok {
				return name
			}
			return g.cppJsonType(t.Underlying())
		}
		switch t.String() {
		case "time.Time":
			return "std::string"
		case "time.Duration":
			return "int64_t"
		case "net/netip.Addr":
			return "std::string"
		}
		if basic, ok := t.Underlying().(*types.Basic); ok {
			return cppBasic(basic)
		}
		return "nlohmann::json"
	case *types.Interface:
		return "nlohmann::json"
	}
	return "nlohmann::json"
}

func cppBasic(t *types.Basic) string {
	switch t.Kind() {
	case types.Bool, types.UntypedBool:
		return "bool"
	case types.Int8, types.Int16, types.Int32:
		return "int32_t"
	case types.Int, types.Int64, types.UntypedInt:
		return "int64_t"
	case types.Uint8, types.Uint16, types.Uint32:
		return "uint32_t"
	case types.Uint, types.Uint64:
		return "uint64_t"
	case types.Float32:
		return "float"
	case types.Float64, types.UntypedFloat:
		return "double"
	case types.String, types.UntypedString:
		return "std::string"
	}
	return "nlohmann::json"
}

// cppTypeName finds the names in a c++ type, each with the namespace it has.
var cppTypeName = regexp.MustCompile(`(?:\w+::)*\w+`)

type hppField struct {
	cppName  string
	jsonName string
	cppType  string
	optional bool
	// the value's fields are written beside the struct's others (ownJsonShape)
	flattened bool
}

// marshaledWireFields declares json fields that a type's custom MarshalJSON
// adds on the wire beyond its tagged fields (which is all the struct model can
// see). Each entry is emitted as an optional member so a caller can leave it
// out and get the go zero-value semantics.
var marshaledWireFields = map[string][]hppField{
	// product_updates is the sign-up "Periodic product updates" line; absent
	// means opted in (see NetworkCreateArgs.MarshalJSON / UnmarshalJSON)
	"NetworkCreateArgs": {{cppName: "product_updates", jsonName: "product_updates", cppType: "bool", optional: true}},
}

// ownJsonShape is how the json that a type's own MarshalJSON writes differs
// from what its fields, or its elements, show.
type ownJsonShape struct {
	// a list that is written as an object: the json name of the element field
	// that names each member
	keyedBy string
	// the go field whose value's fields are written beside the type's others
	flattened string
	// the json names of go fields that carry no tag
	jsonNames map[string]string
}

// ownJsonShapes declares the shape of every data type with a MarshalJSON of
// its own. The wrapper's conversions are generated from the struct, which
// can't show what such a method writes, so generation fails for a type that is
// not declared here (undeclaredJsonShape). An empty shape: the json is what the
// struct model has, with the type's marshaledWireFields.
var ownJsonShapes = map[string]ownJsonShape{
	// the tagged fields, each cap written when its flag is set
	"AgentKeyPolicy":     {},
	"AgentKeyPolicyArgs": {},
	// The c++ struct has neither the event's id nor its props, which are
	// unexported in go: a host hands an event on as the json it got.
	"ClientEvent": {},
	// the plan response's experiments, an object keyed by surface
	"ExperimentAssignmentList": {keyedBy: "surface"},
	// a string wherever it crosses, never the struct (cppJsonType)
	"Id":                {},
	"NetworkCreateArgs": {},
	// the caller's own row, with the two flags beside the row's fields
	"PointsLeaderboardMe": {
		flattened: "Row",
		jsonNames: map[string]string{
			"PointsLeaderboardPublic": "points_leaderboard_public",
			"Ranked":                  "ranked",
		},
	},
	// its conversions are written by hand (hppProvideSecretKeyJson)
	"ProvideSecretKey": {},
	// The c++ struct has no rpc_urls, which are unexported in go.
	"SnChainSettings": {},
	// a string, as Id
	"Time": {},
}

// undeclaredJsonShape is the error of a data type whose own MarshalJSON no
// ownJsonShapes entry describes; nil for a declared one and for a type without
// such a method. The MarshalJSON a list type has from exportedList is not its
// own.
func undeclaredJsonShape(named *types.Named) error {
	name := named.Obj().Name()
	method := types.NewMethodSet(types.NewPointer(named)).Lookup(nil, "MarshalJSON")
	if method == nil || 1 < len(method.Index()) {
		return nil
	}
	if _, ok := ownJsonShapes[name]; !ok {
		return fmt.Errorf("%s has its own MarshalJSON: declare the json it writes in ownJsonShapes", name)
	}
	return nil
}

// hppStructModel returns the fields of a data struct, or listElem set for
// list wrapper types (which become vector aliases)
func (g *gen) hppStructModel(named *types.Named) (fields []hppField, listElem string) {
	st := named.Underlying().(*types.Struct)
	shape := ownJsonShapes[named.Obj().Name()]
	defer func() {
		if listElem == "" {
			fields = append(fields, marshaledWireFields[named.Obj().Name()]...)
		}
	}()
	for i := 0; i < st.NumFields(); i += 1 {
		f := st.Field(i)
		if f.Embedded() {
			if strings.Contains(f.Type().String(), "exportedList") {
				elem := "nlohmann::json"
				if n, ok := types.Unalias(f.Type()).(*types.Named); ok {
					if n.TypeArgs() != nil && n.TypeArgs().Len() == 1 {
						elem = g.cppJsonType(n.TypeArgs().At(0))
					}
				}
				return nil, elem
			}
			continue
		}
		if !f.Exported() {
			continue
		}
		tag := reflectTagLookup(st.Tag(i), "json")
		jsonName := f.Name()
		omitEmpty := false
		if tag != "" {
			parts := strings.Split(tag, ",")
			if parts[0] == "-" {
				continue
			}
			if parts[0] != "" {
				jsonName = parts[0]
			}
			for _, p := range parts[1:] {
				if p == "omitempty" {
					omitEmpty = true
				}
			}
		}
		// a declared json name leaves the c++ member's name as it is
		memberName := cppName(jsonName)
		if declaredName, ok := shape.jsonNames[f.Name()]; ok {
			jsonName = declaredName
		}
		_, isPointer := types.Unalias(f.Type()).(*types.Pointer)
		fields = append(fields, hppField{
			cppName:   memberName,
			jsonName:  jsonName,
			cppType:   g.cppJsonType(f.Type()),
			optional:  isPointer || omitEmpty,
			flattened: shape.flattened != "" && f.Name() == shape.flattened,
		})
	}
	return fields, ""
}

// hppDataTypes emits forward declarations, list aliases, struct definitions in
// dependency order, and to/from json functions
func (g *gen) hppDataTypes(b *strings.Builder) error {
	names := make([]string, 0, len(g.dataTypes))
	for name := range g.dataTypes {
		names = append(names, name)
	}
	sort.Strings(names)

	models := map[string][]hppField{}
	listElems := map[string]string{}
	for _, name := range names {
		if err := undeclaredJsonShape(g.dataTypes[name]); err != nil {
			return err
		}
		fields, listElem := g.hppStructModel(g.dataTypes[name])
		if listElem != "" {
			listElems[name] = listElem
		} else {
			models[name] = fields
		}
	}

	// a struct must be defined after the types it holds directly or inside
	// std::optional / std::map (std::vector supports incomplete types)
	deps := map[string][]string{}
	for name, fields := range models {
		for _, f := range fields {
			for other := range models {
				if f.cppType == other || strings.Contains(f.cppType, "std::map<std::string, "+other+">") {
					deps[name] = append(deps[name], other)
				}
			}
		}
	}

	var order []string
	state := map[string]int{} // 0 unvisited, 1 visiting, 2 done
	var visit func(string) error
	visit = func(name string) error {
		switch state[name] {
		case 1:
			return fmt.Errorf("data type cycle involving %s", name)
		case 2:
			return nil
		}
		state[name] = 1
		sort.Strings(deps[name])
		for _, d := range deps[name] {
			if d != name {
				if err := visit(d); err != nil {
					return err
				}
			}
		}
		state[name] = 2
		order = append(order, name)
		return nil
	}
	for _, name := range names {
		if _, ok := models[name]; ok {
			if err := visit(name); err != nil {
				return err
			}
		}
	}

	// forward declarations, then list aliases, then definitions
	for _, name := range order {
		fmt.Fprintf(b, "struct %s;\n", name)
	}
	b.WriteString("\n")
	for _, name := range names {
		if elem, ok := listElems[name]; ok {
			fmt.Fprintf(b, "using %s = std::vector<%s>;\n", name, elem)
		}
	}
	b.WriteString("\n")

	for _, name := range order {
		fields := models[name]
		fmt.Fprintf(b, "struct %s {\n", name)
		for _, f := range fields {
			cppType := cppTypeName.ReplaceAllStringFunc(f.cppType, func(name string) string {
				// a field with a type's name hides the type in this struct,
				// and GCC 12 then refuses the struct: write that type in full
				hides := slices.ContainsFunc(fields, func(f hppField) bool { return f.cppName == name })
				if _, ok := g.dataTypes[name]; ok && hides {
					return "urnet::" + name
				}
				return name
			})
			if f.optional {
				fmt.Fprintf(b, "\tstd::optional<%s> %s;\n", cppType, f.cppName)
			} else {
				fmt.Fprintf(b, "\t%s %s{};\n", cppType, f.cppName)
			}
		}
		b.WriteString("};\n\n")
	}

	// prototypes first so nested conversions resolve regardless of order
	for _, name := range order {
		fmt.Fprintf(b, "inline void to_json(nlohmann::json& j, const %s& v);\n", name)
		fmt.Fprintf(b, "inline void from_json(const nlohmann::json& j, %s& v);\n", name)
	}
	b.WriteString("\n")

	for _, name := range order {
		fields := models[name]
		if name == "ProvideSecretKey" {
			if len(fields) != 2 ||
				fields[0] != (hppField{cppName: "provide_mode", jsonName: "provide_mode", cppType: "int64_t"}) ||
				fields[1] != (hppField{cppName: "provide_secret_key", jsonName: "provide_secret_key", cppType: "std::string"}) {
				return fmt.Errorf("ProvideSecretKey JSON model changed")
			}
			b.WriteString(hppProvideSecretKeyJson)
			continue
		}
		for _, f := range fields {
			if (f.flattened || ownJsonShapes[f.cppType].keyedBy != "") && !f.optional {
				return fmt.Errorf("%s.%s: a flattened or keyed json field must be optional", name, f.cppName)
			}
		}
		fmt.Fprintf(b, "inline void to_json(nlohmann::json& j, const %s& v) {\n\tj = nlohmann::json::object();\n", name)
		for _, f := range fields {
			if f.flattened {
				fmt.Fprintf(b, "\tif (v.%s) {\n\t\tj.update(nlohmann::json(*v.%s));\n\t}\n", f.cppName, f.cppName)
			} else if keyedBy := ownJsonShapes[f.cppType].keyedBy; keyedBy != "" {
				fmt.Fprintf(b, "\tif (v.%s) {\n\t\tj[\"%s\"] = detail::keyedListToJson(*v.%s, \"%s\");\n\t}\n", f.cppName, f.jsonName, f.cppName, keyedBy)
			} else if f.optional {
				fmt.Fprintf(b, "\tif (v.%s) {\n\t\tj[\"%s\"] = *v.%s;\n\t}\n", f.cppName, f.jsonName, f.cppName)
			} else {
				fmt.Fprintf(b, "\tj[\"%s\"] = v.%s;\n", f.jsonName, f.cppName)
			}
		}
		b.WriteString("}\n")
		fmt.Fprintf(b, "inline void from_json(const nlohmann::json& j, %s& v) {\n\tif (!j.is_object()) {\n\t\treturn;\n\t}\n", name)
		for _, f := range fields {
			if f.flattened {
				fmt.Fprintf(b, "\t{\n\t\t%s tmp{};\n\t\tj.get_to(tmp);\n\t\tv.%s = std::move(tmp);\n\t}\n", f.cppType, f.cppName)
			} else if keyedBy := ownJsonShapes[f.cppType].keyedBy; keyedBy != "" {
				fmt.Fprintf(b, "\tif (auto it = j.find(\"%s\"); it != j.end() && !it->is_null()) {\n\t\t%s tmp{};\n\t\tdetail::keyedListFromJson(*it, \"%s\", tmp);\n\t\tv.%s = std::move(tmp);\n\t}\n", f.jsonName, f.cppType, keyedBy, f.cppName)
			} else if f.optional {
				fmt.Fprintf(b, "\tif (auto it = j.find(\"%s\"); it != j.end() && !it->is_null()) {\n\t\t%s tmp{};\n\t\tit->get_to(tmp);\n\t\tv.%s = std::move(tmp);\n\t}\n", f.jsonName, f.cppType, f.cppName)
			} else {
				fmt.Fprintf(b, "\tif (auto it = j.find(\"%s\"); it != j.end() && !it->is_null()) {\n\t\tit->get_to(v.%s);\n\t}\n", f.jsonName, f.cppName)
			}
		}
		b.WriteString("}\n\n")
	}
	return nil
}

func (g *gen) cppCallbackParams(cm *callbackMethod) []string {
	var params []string
	for _, p := range cm.params {
		n := cppName(snake(p.name))
		switch p.info.kind {
		case kindBool:
			params = append(params, "bool "+n)
		case kindInt, kindTime:
			params = append(params, "int64_t "+n)
		case kindFloat64:
			params = append(params, "double "+n)
		case kindFloat32:
			params = append(params, "float "+n)
		case kindString, kindId:
			params = append(params, "std::string "+n)
		case kindHandle:
			params = append(params, p.info.named.Obj().Name()+" "+n)
		case kindJson:
			if p.info.pointer {
				params = append(params, "std::optional<"+g.cppJsonType(p.info.t)+"> "+n)
			} else {
				params = append(params, g.cppJsonType(p.info.t)+" "+n)
			}
		case kindBytes:
			params = append(params, "const uint8_t* "+n, "int32_t "+n+"_len")
		case kindError:
			params = append(params, "std::optional<std::string> "+n)
		}
	}
	return params
}

func (g *gen) cppCallbackRet(cm *callbackMethod) string {
	if cm.result == nil {
		return "void"
	}
	switch cm.result.kind {
	case kindBool:
		return "bool"
	case kindInt:
		return "int64_t"
	case kindString:
		return "std::string"
	}
	return "void"
}

// cCallbackRet is the TRAMPOLINE's return type, which is not always the c++
// callback's: a std::function returning std::string crosses the c abi as a
// library-allocated char* (see detail::dupCString). Emitting the c++ type for the
// trampoline produced a function that could not convert to its own typedef --
// uncompilable, and invisible until a c++ consumer actually built the wrapper
// for a string-returning callback (the windows client, on FlowOwnerLookup).
func (g *gen) cCallbackRet(cm *callbackMethod) string {
	if cm.result != nil && cm.result.kind == kindString {
		return "char*"
	}
	return g.cppCallbackRet(cm)
}

func (g *gen) hppCallbackAlias(b *strings.Builder, info *callbackInfo) {
	if len(info.methods) == 1 {
		cm := info.methods[0]
		fmt.Fprintf(b, "using %s = std::function<%s(%s)>;\n", info.ifaceName, g.cppCallbackRet(cm), strings.Join(g.cppCallbackParams(cm), ", "))
		return
	}
	fmt.Fprintf(b, "struct %s {\n", info.ifaceName)
	for _, cm := range info.methods {
		fmt.Fprintf(b, "\tstd::function<%s(%s)> %s;\n", g.cppCallbackRet(cm), strings.Join(g.cppCallbackParams(cm), ", "), cppName(snake(cm.name)))
	}
	b.WriteString("};\n")
}

func trampolineName(cm *callbackMethod) string {
	return strings.TrimSuffix(strings.TrimPrefix(cm.typedefName, "urnet_"), "_cb")
}

// hppTrampolines emits the c-compatible trampoline functions for a callback
func (g *gen) hppTrampolines(b *strings.Builder, info *callbackInfo) {
	for _, cm := range info.methods {
		cSig := "void* user_data"
		if 0 < len(cm.cParams) {
			cSig += ", " + strings.Join(cm.cParams, ", ")
		}
		ret := g.cppCallbackRet(cm)
		cRet := g.cCallbackRet(cm)

		// conversions from the c params to the c++ invocation args
		var conv []string
		var args []string
		// The error first: a json argument that does not decode becomes the
		// call's error (detail::parseAnswer), so the callback runs whatever
		// the answer holds. Without an error parameter there is nothing to
		// tell it with, and the call is dropped.
		errorValue := ""
		for _, p := range cm.params {
			if p.info.kind != kindError {
				continue
			}
			n := cppName(snake(p.name))
			errorValue = n + "_v"
			conv = append(conv,
				fmt.Sprintf("\t\tstd::optional<std::string> %s_v;", n),
				fmt.Sprintf("\t\tif (%s) {", n),
				fmt.Sprintf("\t\t\t%s_v = std::string(%s);", n, n),
				"\t\t}")
		}
		for _, p := range cm.params {
			n := cppName(snake(p.name))
			switch p.info.kind {
			case kindBool, kindInt, kindTime, kindFloat64, kindFloat32:
				args = append(args, n)
			case kindString, kindId:
				args = append(args, fmt.Sprintf("std::string(%s ? %s : \"\")", n, n))
			case kindHandle:
				conv = append(conv, fmt.Sprintf("\t\t%s %s_v(%s);", p.info.named.Obj().Name(), n, n))
				args = append(args, fmt.Sprintf("std::move(%s_v)", n))
			case kindJson:
				t := g.cppJsonType(p.info.t)
				// the c parameter carries the _json suffix (see gen.go)
				jn := n + "_json"
				if errorValue != "" {
					valueType := t
					if p.info.pointer {
						valueType = "std::optional<" + t + ">"
					}
					conv = append(conv,
						fmt.Sprintf("\t\t%s %s_v{};", valueType, n),
						fmt.Sprintf("\t\tparseAnswer<%s>(%s, %s_v, %s);", t, jn, n, errorValue))
				} else if p.info.pointer {
					conv = append(conv,
						fmt.Sprintf("\t\tstd::optional<%s> %s_v;", t, n),
						fmt.Sprintf("\t\tif (%s) {", jn),
						fmt.Sprintf("\t\t\t%s_v = parseJson<%s>(%s);", n, t, jn),
						"\t\t}")
				} else {
					conv = append(conv,
						fmt.Sprintf("\t\t%s %s_v{};", t, n),
						fmt.Sprintf("\t\tif (%s) {", jn),
						fmt.Sprintf("\t\t\t%s_v = parseJson<%s>(%s);", n, t, jn),
						"\t\t}")
				}
				args = append(args, fmt.Sprintf("std::move(%s_v)", n))
			case kindBytes:
				args = append(args, n, n+"_len")
			case kindError:
				args = append(args, fmt.Sprintf("std::move(%s_v)", n))
			}
		}

		invokeName := trampolineName(cm)
		argList := strings.Join(args, ", ")

		emitTramp := func(variant string, oneshot bool) {
			fmt.Fprintf(b, "inline %s %s_%s(%s) {\n", cRet, variant, invokeName, cSig)
			fmt.Fprintf(b, "\tauto* f = static_cast<%s*>(user_data);\n", info.ifaceName)
			if ret != "void" {
				fmt.Fprintf(b, "\t%s r{};\n", ret)
			}
			b.WriteString("\ttry {\n")
			for _, c := range conv {
				b.WriteString(c)
				b.WriteString("\n")
			}
			assign := ""
			if ret != "void" {
				assign = "r = "
			}
			if len(info.methods) == 1 {
				fmt.Fprintf(b, "\t\t%s(*f)(%s);\n", assign, argList)
			} else {
				field := cppName(snake(cm.name))
				fmt.Fprintf(b, "\t\tif (f->%s) {\n\t\t\t%sf->%s(%s);\n\t\t}\n", field, assign, field, argList)
			}
			b.WriteString("\t} catch (const std::exception& e) {\n\t\tstd::fprintf(stderr, \"urnet callback error: %s\\n\", e.what());\n\t} catch (...) {\n\t}\n")
			if oneshot {
				b.WriteString("\tdelete f;\n")
			}
			if ret != "void" {
				if cRet != ret {
					// a string result crosses as a library-allocated copy
					// (urnet_copy_string) that go takes ownership of and
					// frees (urnet_free_string)
					b.WriteString("\treturn dupCString(r);\n")
				} else {
					b.WriteString("\treturn r;\n")
				}
			}
			b.WriteString("}\n")
		}

		emitTramp("retained", false)
		if len(info.methods) == 1 {
			emitTramp("oneshot", true)
		}
	}
	b.WriteString("\n")
}

// callbackPolicy decides the lifetime of a std::function passed at a call site:
//   - "sub": owned by the returned Sub
//   - "object": owned by the returned wrapper object
//   - "oneshot": self-deleting after the single result/complete invocation
//   - "receiver": owned by the receiver wrapper
func (g *gen) callbackPolicy(sig *exportSig, cb *callbackInfo) string {
	if sig.result != nil && sig.result.kind == kindHandle {
		if sig.result.named != nil && sig.result.named.Obj().Name() == "Sub" {
			return "sub"
		}
		return "object"
	}
	if len(cb.methods) == 1 {
		switch cb.methods[0].name {
		case "Result", "Complete":
			return "oneshot"
		}
	}
	return "receiver"
}

// hppSignature renders a method/function signature (decl or definition head)
func (g *gen) hppSignature(e *export, class string, definition bool) string {
	sig := e.sig
	var params []string
	for _, p := range sig.params {
		n := cppName(snake(p.name))
		switch p.info.kind {
		case kindBool:
			params = append(params, "bool "+n)
		case kindInt, kindTime:
			params = append(params, "int64_t "+n)
		case kindFloat64:
			params = append(params, "double "+n)
		case kindFloat32:
			params = append(params, "float "+n)
		case kindString, kindId:
			params = append(params, "const std::string& "+n)
		case kindHandle:
			params = append(params, "const "+p.info.named.Obj().Name()+"& "+n)
		case kindJson:
			if p.info.pointer {
				params = append(params, "const std::optional<"+g.cppJsonType(p.info.t)+">& "+n)
			} else {
				params = append(params, "const "+g.cppJsonType(p.info.t)+"& "+n)
			}
		case kindBytes:
			params = append(params, "const uint8_t* "+n, "int32_t "+n+"_len")
		case kindCallback:
			params = append(params, p.cb.ifaceName+" "+n)
		case kindError:
			// the error a callback was handed, as it was handed
			params = append(params, "const std::optional<std::string>& "+n)
		}
	}

	ret := "void"
	if sig.result != nil {
		switch sig.result.kind {
		case kindBool:
			ret = "bool"
		case kindInt, kindTime:
			ret = "int64_t"
		case kindFloat64:
			ret = "double"
		case kindFloat32:
			ret = "float"
		case kindString, kindId:
			ret = "std::string"
		case kindHandle:
			ret = sig.result.named.Obj().Name()
		case kindJson:
			if sig.result.pointer {
				ret = "std::optional<" + g.cppJsonType(sig.result.t) + ">"
			} else {
				ret = g.cppJsonType(sig.result.t)
			}
		}
	}

	name := lowerCamel(sig.goName)
	if definition && class != "" {
		name = class + "::" + name
	}
	qual := ""
	if class != "" {
		qual = " const"
	}
	prefix := ""
	if definition {
		prefix = "inline "
	}
	return fmt.Sprintf("%s%s %s(%s)%s", prefix, ret, name, strings.Join(params, ", "), qual)
}

// hppCallable renders the inline definition of a method or free function
func (g *gen) hppCallable(b *strings.Builder, e *export, class string) {
	sig := e.sig
	var body []string
	var callArgs []string
	if class != "" {
		callArgs = append(callArgs, "handle()")
	}

	var retainLines []string // emitted after a handle result is constructed

	for _, p := range sig.params {
		n := cppName(snake(p.name))
		switch p.info.kind {
		case kindBool, kindInt, kindTime, kindFloat64, kindFloat32:
			callArgs = append(callArgs, n)
		case kindString, kindId:
			callArgs = append(callArgs, n+".c_str()")
		case kindHandle:
			callArgs = append(callArgs, n+".handle()")
		case kindJson:
			if p.info.pointer {
				body = append(body,
					fmt.Sprintf("\tstd::string %s_json;", n),
					fmt.Sprintf("\tconst char* %s_c = nullptr;", n),
					fmt.Sprintf("\tif (%s) {", n),
					fmt.Sprintf("\t\t%s_json = nlohmann::json(*%s).dump();", n, n),
					fmt.Sprintf("\t\t%s_c = %s_json.c_str();", n, n),
					"\t}")
				callArgs = append(callArgs, n+"_c")
			} else {
				body = append(body, fmt.Sprintf("\tstd::string %s_json = nlohmann::json(%s).dump();", n, n))
				callArgs = append(callArgs, n+"_json.c_str()")
			}
		case kindBytes:
			callArgs = append(callArgs, n, n+"_len")
		case kindCallback:
			policy := g.callbackPolicy(sig, p.cb)
			target := p.cb.ifaceName
			if policy == "oneshot" {
				body = append(body, fmt.Sprintf("\tauto* %s_fn = %s ? new %s(std::move(%s)) : nullptr;", n, cbTruthy(p.cb, n), target, n))
			} else {
				body = append(body,
					fmt.Sprintf("\tstd::shared_ptr<%s> %s_fn;", target, n),
					fmt.Sprintf("\tif (%s) {", cbTruthy(p.cb, n)),
					fmt.Sprintf("\t\t%s_fn = std::make_shared<%s>(std::move(%s));", n, target, n),
					"\t}")
			}
			variant := "retained"
			if policy == "oneshot" {
				variant = "oneshot"
			}
			for _, cm := range p.cb.methods {
				callArgs = append(callArgs, fmt.Sprintf("%s_fn ? &detail::%s_%s : nullptr", n, variant, trampolineName(cm)))
			}
			if policy == "oneshot" {
				callArgs = append(callArgs, n+"_fn")
			} else {
				callArgs = append(callArgs, n+"_fn.get()")
				switch policy {
				case "sub", "object":
					retainLines = append(retainLines,
						fmt.Sprintf("\tif (%s_fn) {", n),
						fmt.Sprintf("\t\tr.retain(%s_fn);", n),
						"\t}")
				case "receiver":
					// a method's receiver keeps it; a free function has no
					// receiver, so the process does
					retainCall := "retain"
					if class == "" {
						retainCall = "detail::retainForProcess"
					}
					body = append(body,
						fmt.Sprintf("\tif (%s_fn) {", n),
						fmt.Sprintf("\t\t%s(%s_fn);", retainCall, n),
						"\t}")
				}
			}
		case kindError:
			// no error crosses as NULL
			callArgs = append(callArgs, fmt.Sprintf("%s ? %s->c_str() : nullptr", n, n))
		}
	}

	errCall := ""
	if sig.hasError {
		body = append(body, "\tchar* err_c = nullptr;")
		callArgs = append(callArgs, "&err_c")
		errCall = "\tif (err_c) {\n\t\tdetail::throwError(err_c);\n\t}"
	}

	call := fmt.Sprintf("%s(%s)", e.cName, strings.Join(callArgs, ", "))

	fmt.Fprintf(b, "%s {\n", g.hppSignature(e, class, true))

	switch {
	case sig.result == nil && !sig.hasError:
		body = append(body, "\t"+call+";")
	case sig.result == nil && sig.hasError:
		body = append(body,
			"\tbool ok = "+call+";",
			errCall,
			fmt.Sprintf("\tif (!ok) {\n\t\tthrow Error(\"urnet: %s failed\");\n\t}", e.cName))
	default:
		switch sig.result.kind {
		case kindBool:
			body = append(body, "\tbool r = "+call+";")
		case kindInt, kindTime:
			body = append(body, "\tint64_t r = "+call+";")
		case kindFloat64:
			body = append(body, "\tdouble r = "+call+";")
		case kindFloat32:
			body = append(body, "\tfloat r = "+call+";")
		case kindString, kindId, kindJson:
			body = append(body, "\tchar* r_c = "+call+";")
		case kindHandle:
			body = append(body, fmt.Sprintf("\t%s r(%s);", sig.result.named.Obj().Name(), call))
		}
		if sig.hasError {
			body = append(body, errCall)
		}
		body = append(body, retainLines...)
		switch sig.result.kind {
		case kindBool, kindInt, kindTime, kindFloat64, kindFloat32, kindHandle:
			body = append(body, "\treturn r;")
		case kindString, kindId:
			body = append(body, "\treturn detail::takeString(r_c);")
		case kindJson:
			t := g.cppJsonType(sig.result.t)
			// a getter's json is no answer: it has no error to be read as
			decode := "parseJson"
			if sig.hasError {
				decode = "parseResult"
			}
			if sig.result.pointer {
				body = append(body,
					"\tauto r_s = detail::takeStringOpt(r_c);",
					"\tif (!r_s) {\n\t\treturn std::nullopt;\n\t}",
					fmt.Sprintf("\treturn detail::%s<%s>(r_s->c_str());", decode, t))
			} else {
				body = append(body,
					"\tauto r_s = detail::takeStringOpt(r_c);",
					fmt.Sprintf("\tif (!r_s) {\n\t\treturn %s{};\n\t}", t),
					fmt.Sprintf("\treturn detail::%s<%s>(r_s->c_str());", decode, t))
			}
		}
	}

	for _, line := range body {
		if line != "" {
			b.WriteString(line)
			b.WriteString("\n")
		}
	}
	b.WriteString("}\n")
}

// cbTruthy renders the "callback provided" check for single or multi-method callbacks
func cbTruthy(cb *callbackInfo, n string) string {
	if len(cb.methods) == 1 {
		return n
	}
	var checks []string
	for _, cm := range cb.methods {
		checks = append(checks, "static_cast<bool>("+n+"."+cppName(snake(cm.name))+")")
	}
	return "(" + strings.Join(checks, " || ") + ")"
}
