// bf-llave firma las aprobaciones HITL y las specs ASDD con una llave del
// Secure Enclave de la Mac protegida con Touch ID.
//
//	bf-llave crear   <archivo-llave>   crea la llave y escribe su clave pública
//	bf-llave publica <archivo-llave>   escribe la clave pública (sin Touch ID)
//	bf-llave firmar  <archivo-llave>   lee el mensaje por stdin y escribe la firma
//
// La clave privada nunca sale del chip: el archivo guarda una referencia
// cifrada que solo ese Secure Enclave puede usar. Cada firma exige Touch ID
// (.biometryCurrentSet: si cambian las huellas registradas, la llave deja de
// valer y hay que crear otra). El texto del aviso de Touch ID sale del propio
// mensaje (rama y commit, o id y hash de la spec), no de quien llama.
//
// Clave pública y firma van en base64: DER SubjectPublicKeyInfo (P-256) y
// firma ECDSA DER sobre SHA-256 del mensaje.
//
// Compilar: swiftc -O 6_Filtro_de_Riesgo/llave/main.swift -o 6_Filtro_de_Riesgo/bf-llave

import CryptoKit
import Foundation
import LocalAuthentication

func fail(_ msg: String) -> Never {
    FileHandle.standardError.write(("bf-llave: " + msg + "\n").data(using: .utf8)!)
    exit(1)
}

func loadKey(_ path: String, context: LAContext? = nil) -> SecureEnclave.P256.Signing.PrivateKey {
    guard let blob = FileManager.default.contents(atPath: path) else {
        fail("no se pudo leer la llave \(path): créala con «bf-llave crear»")
    }
    do {
        return try SecureEnclave.P256.Signing.PrivateKey(dataRepresentation: blob, authenticationContext: context)
    } catch {
        fail("la llave \(path) no es de este Secure Enclave o ya no vale (¿cambiaron las huellas?): \(error)")
    }
}

// reason construye el aviso de Touch ID a partir de los datos que se firman.
func reason(_ msg: Data) -> String {
    guard let obj = try? JSONSerialization.jsonObject(with: msg) as? [String: Any],
          let formato = obj["formato"] as? String else {
        fail("mensaje de aprobación inválido")
    }
    switch formato {
    case "bf-gate-approval-v1":
        guard let branch = obj["branch"] as? String, let head = obj["head"] as? String else {
            fail("el mensaje no es una aprobación de gate (bf-gate-approval-v1)")
        }
        return "aprobar la integración de \(branch) (commit \(head.prefix(12)))"
    case "bf-spec-approval-v1":
        guard let id = obj["id"] as? String, !id.isEmpty,
              let hash = obj["approval_hash"] as? String, hash.count == 64,
              hash.allSatisfy({ $0.isHexDigit }) else {
            fail("id o approval_hash inválido en la aprobación de spec")
        }
        return "aprobar la spec \(id) (hash \(hash.prefix(12)))"
    default:
        fail("formato de aprobación desconocido")
    }
}

let args = CommandLine.arguments
guard args.count == 3 else {
    fail("uso: bf-llave crear|publica|firmar <archivo-llave>")
}
let path = args[2]
guard SecureEnclave.isAvailable else {
    fail("esta Mac no tiene Secure Enclave")
}

switch args[1] {
case "crear":
    if FileManager.default.fileExists(atPath: path) {
        fail("\(path) ya existe: no se sobrescribe una llave")
    }
    var cfErr: Unmanaged<CFError>?
    guard let access = SecAccessControlCreateWithFlags(
        nil, kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
        [.privateKeyUsage, .biometryCurrentSet], &cfErr)
    else {
        fail("control de acceso: \(String(describing: cfErr?.takeRetainedValue()))")
    }
    let key: SecureEnclave.P256.Signing.PrivateKey
    do {
        key = try SecureEnclave.P256.Signing.PrivateKey(accessControl: access)
    } catch {
        fail("no se pudo crear la llave (¿Touch ID configurado?): \(error)")
    }
    let dir = (path as NSString).deletingLastPathComponent
    if !dir.isEmpty {
        try? FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true,
                                                 attributes: [.posixPermissions: 0o700])
    }
    guard FileManager.default.createFile(atPath: path, contents: key.dataRepresentation,
                                         attributes: [.posixPermissions: 0o600])
    else {
        fail("no se pudo escribir \(path)")
    }
    print(key.publicKey.derRepresentation.base64EncodedString())
case "publica":
    print(loadKey(path).publicKey.derRepresentation.base64EncodedString())
case "firmar":
    let msg = FileHandle.standardInput.readDataToEndOfFile()
    let ctx = LAContext()
    ctx.localizedReason = reason(msg)
    let key = loadKey(path, context: ctx)
    do {
        print(try key.signature(for: msg).derRepresentation.base64EncodedString())
    } catch {
        fail("firma cancelada o Touch ID no superado: \(error)")
    }
default:
    fail("orden desconocida \(args[1]): crear|publica|firmar")
}
