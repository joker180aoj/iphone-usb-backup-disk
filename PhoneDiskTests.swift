import Foundation

// These fixtures belong only to the test executable built by test.sh.
@main struct PhoneDiskTests {
    @MainActor static func main() throws {
        let model = DiskModel()
        func result(_ json: String) throws -> ResultLine {
            try JSONDecoder().decode(ResultLine.self, from: Data(json.utf8))
        }
        let a =
            #"{"id":"first","name":"同名手机","model":"iPhone X (iPhone10,3)","version":"16.6","serial":"1001","tail":"AAC123","reason":""}"#
        let b =
            #"{"id":"second","name":"同名手机","model":"iPhone X (iPhone10,3)","version":"16.7.16","serial":"1001","tail":"BBB234","reason":""}"#
        let other =
            #"{"id":"third","name":"其他手机","model":"iPhone11,2","version":"16.6","serial":"1002","tail":"CCC345","reason":"仅支持 iPhone X"}"#
        func list(_ entries: [String]) throws {
            model.receive(
                try result(#"{"kind":"devices","text":"","devices":[\#(entries.joined(separator: ","))]}"#))
        }
        try list([])
        precondition(!model.canStart)
        try list([a, other])
        precondition(!model.canStart)
        model.select(model.devices[1])
        precondition(!model.canStart)
        try list([a, b])
        precondition(
            !model.canStart && model.needsConfirmation && model.devices[0].shortIDs != model.devices[1].shortIDs)
        model.select(model.devices[1])
        precondition(model.selected?.id == "second" && model.canStart)
        model.active = true
        model.select(model.devices[0])
        precondition(model.selected?.id == "second" && !model.canStart)
        model.receive(
            try result(
                #"{"kind":"ready","text":"","space":{"phoneTotal":100,"phoneFree":50,"diskTotal":60,"diskFree":40}}"#
            ))
        precondition(model.canRefresh && model.canEject && model.space?.diskFree == 40)
        model.receive(try result(#"{"kind":"warning","text":"已断开"}"#))
        precondition(model.canEject && !model.canRefresh && model.space == nil)
        model.receive(try result(#"{"kind":"done","text":""}"#))
        model.active = false
        model.receive(try result(#"{"kind":"speed","text":"ok","write":12.3,"read":20.1,"delay":1.2}"#))
        precondition(model.speedResult?.read == 20.1)
        try list([a])
        precondition(model.speedResult == nil && !model.canStart)
        model.select(model.devices[0])
        model.receive(try result(#"{"kind":"changed","text":"需重新选择"}"#))
        precondition(!model.canStart && model.devices.isEmpty && model.selected == nil)
        let fresh = DiskModel()
        fresh.receive(try result(#"{"kind":"devices","text":"","devices":[\#(a)]}"#))
        precondition(fresh.canStart && fresh.selected?.id == "first")
        print("PASS Swift device selection, event decoding, capacity, disconnect and eject state")
    }
}
