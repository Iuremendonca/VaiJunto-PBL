// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

/*
 * VaiJunto: livro-razão do consórcio de caronas.
 *
 * Guarda na blockchain o que nenhuma empresa sozinha pode controlar:
 *   - o TOKEN (créditos em centavos) com que os passageiros pagam;
 *   - a CUSTÓDIA (escrow) do valor de cada itinerário, da reserva até a conclusão;
 *   - as REGRAS DE CANCELAMENTO (devolução/retenção), aplicadas pelo contrato;
 *   - a REPUTAÇÃO (avaliações e ocorrências), ligada à conta do usuário.
 *
 * Quem pode o quê:
 *   - EMPRESAS (fixadas na implantação) registram usuários, emitem créditos comprados
 *     com dinheiro real e RETRANSMITEM as operações dos usuários (pagam o gás).
 *   - USUÁRIOS autorizam cada operação de valor ou de reputação ASSINANDO-A com a
 *     própria chave privada. O contrato confere a assinatura (ecrecover), então nenhuma
 *     empresa consegue gastar créditos alheios, reservar em nome de outro ou avaliar
 *     se passando por alguém.
 *   - Não existe função de administrador para apagar ou editar registros: nem quem
 *     implantou o contrato consegue.
 */
contract VaiJunto {
    // =========================================================================
    // Tipos
    // =========================================================================
    enum Tipo { Nenhum, Passageiro, Motorista }
    enum Estado { Inexistente, Reservado, Concluido, Cancelado }
    enum TipoOcorrencia { AusenciaEmbarque, CancelamentoTardio, Denuncia }

    struct Usuario {
        string id;        // login do usuário no sistema VaiJunto
        address empresa;  // empresa em que está cadastrado HOJE (pode migrar)
        Tipo tipo;
        bytes32 documento; // hash do documento (ex.: CPF): uma identidade por pessoa
        uint64 desde;
    }

    struct Trecho {
        address motorista;
        bytes32 carona;  // keccak256 do id da carona no sistema (liga o trecho à carona do motorista)
        uint256 valor;   // centavos
        uint64 saida;    // unix (segundos)
        uint64 chegada;  // unix (segundos)
    }

    struct Itinerario {
        address passageiro;
        address empresa;     // empresa do passageiro (quem recebeu o pagamento)
        uint256 total;       // centavos em custódia
        uint64 primeiraSaida;
        uint64 ultimaChegada;
        Estado estado;
    }

    struct Avaliacao {
        bytes32 itinerario;
        address avaliador;
        uint8 nota; // 1 a 5
        string comentario;
        uint64 quando;
    }

    struct Ocorrencia {
        bytes32 itinerario;
        address autor; // quem registrou (o próprio contrato, no caso de cancelamento tardio)
        TipoOcorrencia tipo;
        string descricao;
        uint64 quando;
    }

    // =========================================================================
    // Regras acordadas pelo consórcio (imutáveis: fazem parte do código)
    // =========================================================================
    uint64 public constant PRAZO_SEM_MULTA = 24 hours; // cancelar antes disso: devolução integral
    uint64 public constant PRAZO_TARDIO = 1 hours;     // cancelar depois disso: cancelamento tardio
    uint256 public constant RETENCAO_NO_PRAZO = 20;    // % retido entre 24h e 1h antes da saída
    uint256 public constant RETENCAO_TARDIA = 50;      // % retido com menos de 1h (ou após a saída)
    uint64 public constant PRAZO_LIBERACAO = 1 hours;  // após a chegada, qualquer um pode liberar o pagamento
    uint256 public constant MAX_TRECHOS = 6;

    // =========================================================================
    // Estado
    // =========================================================================
    address[] private _empresas;
    mapping(address => bool) public ehEmpresa;

    mapping(address => Usuario) public usuarios;
    mapping(bytes32 => address) public contaDoDocumento; // keccak(documento, tipo) => conta

    mapping(address => uint256) public saldoDe;
    uint256 public totalEmCustodia;

    mapping(bytes32 => Itinerario) public itinerarios;
    mapping(bytes32 => Trecho[]) private _trechos;
    mapping(bytes32 => bytes32[]) private _itinerariosDaCarona; // carona => itinerários que a usam
    mapping(bytes32 => bool) public caronaCancelada; // carona cancelada não aceita reserva nova

    mapping(bytes32 => bool) public assinaturaUsada; // impede reaproveitar uma autorização (replay)

    mapping(address => Avaliacao[]) private _avaliacoes;   // avaliações RECEBIDAS
    mapping(address => Ocorrencia[]) private _ocorrencias; // ocorrências CONTRA o usuário
    mapping(address => uint256) public somaNotas;
    mapping(address => uint256) public totalAvaliacoes;
    mapping(bytes32 => bool) private _jaRegistrado; // uma avaliação/ocorrência por (itinerário, trecho, autor, tipo)

    // =========================================================================
    // Eventos: o histórico auditável (qualquer nó responde por eles)
    // =========================================================================
    event UsuarioRegistrado(address indexed conta, string id, address indexed empresa, Tipo tipo);
    event UsuarioMigrado(address indexed conta, address indexed deEmpresa, address indexed paraEmpresa);
    event Credito(address indexed conta, address indexed empresa, uint256 valor);
    event Resgate(address indexed conta, address indexed empresa, uint256 valor);
    event Reservado(bytes32 indexed itinerario, address indexed passageiro, address indexed empresa, uint256 total);
    event Pagamento(bytes32 indexed itinerario, address indexed motorista, address indexed empresaMotorista,
                    address empresaPassageiro, uint256 valor);
    event Devolucao(bytes32 indexed itinerario, address indexed passageiro, uint256 valor);
    event Concluido(bytes32 indexed itinerario);
    event Cancelado(bytes32 indexed itinerario, address indexed solicitante, uint256 percentualRetido);
    event CaronaCancelada(bytes32 indexed carona, address indexed motorista, uint256 itinerariosReembolsados);
    event Avaliado(bytes32 indexed itinerario, address indexed avaliador, address indexed avaliado,
                   uint8 nota, string comentario);
    event OcorrenciaRegistrada(bytes32 indexed itinerario, address indexed autor, address indexed alvo,
                               TipoOcorrencia tipo, string descricao);

    modifier soEmpresa() {
        require(ehEmpresa[msg.sender], "apenas empresas do consorcio");
        _;
    }

    constructor(address[] memory empresas_) {
        require(empresas_.length > 0, "informe as empresas");
        for (uint256 i = 0; i < empresas_.length; i++) {
            require(empresas_[i] != address(0) && !ehEmpresa[empresas_[i]], "empresa invalida");
            ehEmpresa[empresas_[i]] = true;
            _empresas.push(empresas_[i]);
        }
    }

    // =========================================================================
    // Identidade
    // =========================================================================

    /// A empresa vincula a conta (chave pública) do usuário ao seu cadastro.
    /// O documento é único no consórcio inteiro: quem já tem histórico não ganha conta nova
    /// ao trocar de empresa. Deve usar migrarUsuario, e o histórico vai junto.
    function registrarUsuario(address conta, string calldata id, Tipo tipo, bytes32 documento) external soEmpresa {
        require(conta != address(0) && tipo != Tipo.Nenhum, "dados invalidos");
        require(usuarios[conta].tipo == Tipo.Nenhum, "conta ja registrada");
        bytes32 chave = keccak256(abi.encodePacked(documento, tipo));
        require(contaDoDocumento[chave] == address(0), "documento ja registrado no consorcio");

        contaDoDocumento[chave] = conta;
        usuarios[conta] = Usuario(id, msg.sender, tipo, documento, uint64(block.timestamp));
        emit UsuarioRegistrado(conta, id, msg.sender, tipo);
    }

    /// Uma empresa assume um usuário vindo de outra. Exige a assinatura do próprio usuário;
    /// saldo, avaliações e ocorrências continuam na mesma conta.
    function migrarUsuario(address conta, uint256 sal, bytes calldata assinatura) external soEmpresa {
        Usuario storage u = usuarios[conta];
        require(u.tipo != Tipo.Nenhum, "usuario inexistente");
        require(u.empresa != msg.sender, "usuario ja pertence a esta empresa");
        _verificar(conta, keccak256(abi.encodePacked("MIGRAR", msg.sender, sal)), assinatura);

        emit UsuarioMigrado(conta, u.empresa, msg.sender);
        u.empresa = msg.sender;
    }

    // =========================================================================
    // Token
    // =========================================================================

    /// Créditos comprados pelo usuário na empresa dele (entrada de dinheiro real).
    function emitirCredito(address conta, uint256 valor) external soEmpresa {
        require(usuarios[conta].empresa == msg.sender, "usuario nao pertence a esta empresa");
        require(valor > 0, "valor invalido");
        saldoDe[conta] += valor;
        emit Credito(conta, msg.sender, valor);
    }

    /// O usuário (em geral o motorista) troca créditos por dinheiro na empresa dele.
    /// É o REPASSE: fica registrado, então "nunca recebi" pode ser conferido por qualquer um.
    function resgatar(address conta, uint256 valor, uint256 sal, bytes calldata assinatura) external soEmpresa {
        require(usuarios[conta].empresa == msg.sender, "usuario nao pertence a esta empresa");
        require(valor > 0 && saldoDe[conta] >= valor, "saldo insuficiente");
        _verificar(conta, keccak256(abi.encodePacked("RESGATAR", valor, sal)), assinatura);
        saldoDe[conta] -= valor;
        emit Resgate(conta, msg.sender, valor);
    }

    // =========================================================================
    // Custódia do itinerário
    // =========================================================================

    /// Compromete os créditos do passageiro no momento da confirmação da reserva.
    /// O passageiro assina o id, o total e a lista exata de trechos (motorista, valor, horários):
    /// a empresa não consegue alterar valores nem destinatários.
    function reservar(bytes32 id, address passageiro, Trecho[] calldata trechos, bytes calldata assinatura)
        external soEmpresa
    {
        require(usuarios[passageiro].tipo == Tipo.Passageiro, "passageiro nao registrado");
        require(usuarios[passageiro].empresa == msg.sender, "o pagamento e feito pela empresa do passageiro");
        require(itinerarios[id].estado == Estado.Inexistente, "itinerario ja existe");
        require(trechos.length > 0 && trechos.length <= MAX_TRECHOS, "quantidade de trechos invalida");

        uint256 total;
        bytes32 hashTrechos;
        uint64 primeiraSaida = type(uint64).max;
        uint64 ultimaChegada;
        for (uint256 i = 0; i < trechos.length; i++) {
            Trecho calldata t = trechos[i];
            require(usuarios[t.motorista].tipo == Tipo.Motorista, "motorista nao registrado");
            require(t.chegada > t.saida, "trecho invalido"); // valor 0 = carona gratuita
            require(!caronaCancelada[t.carona], "carona cancelada pelo motorista");
            total += t.valor;
            hashTrechos = keccak256(abi.encodePacked(hashTrechos, t.motorista, t.carona, t.valor, t.saida, t.chegada));
            if (t.saida < primeiraSaida) primeiraSaida = t.saida;
            if (t.chegada > ultimaChegada) ultimaChegada = t.chegada;
            _trechos[id].push(t);
            _itinerariosDaCarona[t.carona].push(id);
        }

        _verificar(passageiro, keccak256(abi.encodePacked("RESERVAR", id, total, hashTrechos)), assinatura);
        require(saldoDe[passageiro] >= total, "saldo insuficiente");

        saldoDe[passageiro] -= total;
        totalEmCustodia += total;
        itinerarios[id] = Itinerario(passageiro, msg.sender, total, primeiraSaida, ultimaChegada, Estado.Reservado);
        emit Reservado(id, passageiro, msg.sender, total);
    }

    /// Libera o valor a TODOS os motoristas do itinerário numa única transação
    /// (ou todos recebem, ou ninguém recebe). Pode ser chamada:
    ///   - com a assinatura do passageiro confirmando a viagem; ou
    ///   - por qualquer um, sem assinatura, depois de PRAZO_LIBERACAO após a última chegada.
    function concluir(bytes32 id, bytes calldata assinatura) external {
        Itinerario storage it = itinerarios[id];
        require(it.estado == Estado.Reservado, "itinerario nao esta reservado");
        if (assinatura.length > 0) {
            _verificar(it.passageiro, keccak256(abi.encodePacked("CONCLUIR", id)), assinatura);
        } else {
            require(block.timestamp >= it.ultimaChegada + PRAZO_LIBERACAO, "viagem ainda nao concluida");
        }

        it.estado = Estado.Concluido;
        totalEmCustodia -= it.total;
        Trecho[] storage ts = _trechos[id];
        for (uint256 i = 0; i < ts.length; i++) {
            _pagar(id, it, ts[i].motorista, ts[i].valor);
        }
        emit Concluido(id);
    }

    /// Cancelamento pedido pelo passageiro. O percentual retido sai do relógio da REDE
    /// (block.timestamp), e não do servidor da empresa que recebeu o pedido.
    function cancelarPorPassageiro(bytes32 id, bytes calldata assinatura) external soEmpresa {
        Itinerario storage it = itinerarios[id];
        require(it.estado == Estado.Reservado, "itinerario nao esta reservado");
        _verificar(it.passageiro, keccak256(abi.encodePacked("CANCELAR", id)), assinatura);

        uint256 retencao;
        if (block.timestamp + PRAZO_SEM_MULTA <= it.primeiraSaida) {
            retencao = 0;
        } else if (block.timestamp + PRAZO_TARDIO <= it.primeiraSaida) {
            retencao = RETENCAO_NO_PRAZO;
        } else {
            retencao = RETENCAO_TARDIA;
            _ocorrencia(id, address(this), it.passageiro, TipoOcorrencia.CancelamentoTardio,
                        "cancelamento do passageiro a menos de 1h da saida");
        }
        _liquidarCancelamento(id, it, it.passageiro, retencao);
    }

    /// O motorista cancela uma carona inteira: TODOS os itinerários reservados que usam essa carona,
    /// de passageiros de qualquer empresa, são reembolsados integralmente numa única transação.
    /// Basta uma assinatura do motorista. O servidor dele não precisa conhecer os itinerários
    /// das outras empresas, porque o contrato os encontra pelo índice carona => itinerários.
    /// Se faltar menos de 1h para a saída de algum trecho afetado, registra cancelamento tardio.
    function cancelarCarona(bytes32 carona, address motorista, bytes calldata assinatura) external soEmpresa {
        _verificar(motorista, keccak256(abi.encodePacked("CANCELAR_CARONA", carona)), assinatura);
        // Fecha a carona: uma reserva que chegar à rede DEPOIS deste cancelamento é recusada
        // (sem isso ela ficaria "órfã", reservada numa carona que não existe mais)
        caronaCancelada[carona] = true;

        bytes32[] storage lista = _itinerariosDaCarona[carona];
        uint256 reembolsados;
        bool tardio;
        for (uint256 i = 0; i < lista.length; i++) {
            bytes32 id = lista[i];
            Itinerario storage it = itinerarios[id];
            if (it.estado != Estado.Reservado) continue; // já concluído/cancelado (ou repetido na lista)
            (bool dirige, uint64 saida) = _trechoDaCarona(id, carona, motorista);
            if (!dirige) continue; // só cancela itinerários em que ESTE motorista dirige essa carona
            if (block.timestamp + PRAZO_TARDIO > saida) tardio = true;
            _liquidarCancelamento(id, it, motorista, 0);
            reembolsados++;
        }
        if (tardio) {
            _ocorrencia(carona, address(this), motorista, TipoOcorrencia.CancelamentoTardio,
                        "carona cancelada pelo motorista a menos de 1h da saida");
        }
        emit CaronaCancelada(carona, motorista, reembolsados);
    }

    // =========================================================================
    // Reputação
    // =========================================================================

    /// O passageiro avalia o motorista de um trecho, ou o motorista avalia o passageiro.
    /// Só para itinerário CONCLUÍDO e só por quem participou dele: ninguém avalia sem ter viajado.
    function avaliar(bytes32 id, uint256 indiceTrecho, address avaliador, uint8 nota,
                     string calldata comentario, bytes calldata assinatura) external soEmpresa {
        require(itinerarios[id].estado == Estado.Concluido, "so e possivel avaliar viagens concluidas");
        require(nota >= 1 && nota <= 5, "nota deve ser de 1 a 5");
        address avaliado = _contraparte(id, indiceTrecho, avaliador);
        _marcarUnico(keccak256(abi.encodePacked("AVALIAR", id, indiceTrecho, avaliador)));
        _verificar(avaliador,
            keccak256(abi.encodePacked("AVALIAR", id, indiceTrecho, nota, keccak256(bytes(comentario)))),
            assinatura);

        _avaliacoes[avaliado].push(Avaliacao(id, avaliador, nota, comentario, uint64(block.timestamp)));
        somaNotas[avaliado] += nota;
        totalAvaliacoes[avaliado] += 1;
        emit Avaliado(id, avaliador, avaliado, nota, comentario);
    }

    /// Ausência no embarque (o motorista registra contra o passageiro, após a saída)
    /// ou denúncia (qualquer participante contra a contraparte do trecho).
    /// O cancelamento tardio só é registrado pelo próprio contrato.
    function registrarOcorrencia(bytes32 id, uint256 indiceTrecho, address autor, TipoOcorrencia tipo,
                                 string calldata descricao, bytes calldata assinatura) external soEmpresa {
        require(tipo != TipoOcorrencia.CancelamentoTardio, "registrado automaticamente pelo contrato");
        require(itinerarios[id].estado != Estado.Inexistente, "itinerario inexistente");
        address alvo = _contraparte(id, indiceTrecho, autor);
        if (tipo == TipoOcorrencia.AusenciaEmbarque) {
            require(autor == _trechos[id][indiceTrecho].motorista, "apenas o motorista registra ausencia");
            require(itinerarios[id].estado != Estado.Cancelado, "itinerario cancelado");
            require(block.timestamp >= _trechos[id][indiceTrecho].saida, "o trecho ainda nao saiu");
        }
        _marcarUnico(keccak256(abi.encodePacked("OCORRENCIA", id, indiceTrecho, autor, uint8(tipo))));
        _verificar(autor,
            keccak256(abi.encodePacked("OCORRENCIA", id, indiceTrecho, uint8(tipo), keccak256(bytes(descricao)))),
            assinatura);
        _ocorrencia(id, autor, alvo, tipo, descricao);
    }

    // =========================================================================
    // Consultas (auditoria): leitura direta de qualquer nó, sem passar por empresa
    // =========================================================================
    function empresas() external view returns (address[] memory) { return _empresas; }
    function trechosDe(bytes32 id) external view returns (Trecho[] memory) { return _trechos[id]; }
    function itinerariosDaCarona(bytes32 carona) external view returns (bytes32[] memory) { return _itinerariosDaCarona[carona]; }
    function avaliacoesDe(address conta) external view returns (Avaliacao[] memory) { return _avaliacoes[conta]; }
    function ocorrenciasDe(address conta) external view returns (Ocorrencia[] memory) { return _ocorrencias[conta]; }

    /// Nota média x100 (ex.: 450 = 4,50), quantidade de avaliações e de ocorrências.
    function reputacao(address conta) external view returns (uint256 mediaX100, uint256 avaliacoes, uint256 ocorrencias) {
        avaliacoes = totalAvaliacoes[conta];
        mediaX100 = avaliacoes == 0 ? 0 : (somaNotas[conta] * 100) / avaliacoes;
        ocorrencias = _ocorrencias[conta].length;
    }

    // =========================================================================
    // Internos
    // =========================================================================

    /// Confere que `conta` assinou `conteudo`. A mensagem assinada inclui a rede (chainid)
    /// e este contrato, para a assinatura não valer em outra rede/contrato, e cada assinatura
    /// só pode ser usada uma vez.
    function _verificar(address conta, bytes32 conteudo, bytes calldata assinatura) internal {
        bytes32 digesto = keccak256(abi.encodePacked(block.chainid, address(this), conta, conteudo));
        require(!assinaturaUsada[digesto], "autorizacao ja utilizada");
        bytes32 mensagem = keccak256(abi.encodePacked("\x19Ethereum Signed Message:\n32", digesto));
        require(_recuperar(mensagem, assinatura) == conta, "assinatura invalida");
        assinaturaUsada[digesto] = true;
    }

    function _recuperar(bytes32 mensagem, bytes calldata sig) internal pure returns (address) {
        require(sig.length == 65, "assinatura invalida");
        bytes32 r = bytes32(sig[0:32]);
        bytes32 s = bytes32(sig[32:64]);
        uint8 v = uint8(sig[64]);
        if (v < 27) v += 27;
        // s na metade inferior: impede a variante "maleável" da mesma assinatura
        require(uint256(s) <= 0x7FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF5D576E7357A4501DDFE92F46681B20A0, "assinatura invalida");
        require(v == 27 || v == 28, "assinatura invalida");
        address quem = ecrecover(mensagem, v, r, s);
        require(quem != address(0), "assinatura invalida");
        return quem;
    }

    function _pagar(bytes32 id, Itinerario storage it, address motorista, uint256 valor) internal {
        if (valor == 0) return;
        saldoDe[motorista] += valor;
        emit Pagamento(id, motorista, usuarios[motorista].empresa, it.empresa, valor);
    }

    /// Retém `retencao`% de cada trecho para o respectivo motorista e devolve o resto ao passageiro.
    function _liquidarCancelamento(bytes32 id, Itinerario storage it, address solicitante, uint256 retencao) internal {
        it.estado = Estado.Cancelado;
        totalEmCustodia -= it.total;
        uint256 retido;
        Trecho[] storage ts = _trechos[id];
        for (uint256 i = 0; i < ts.length; i++) {
            uint256 parte = (ts[i].valor * retencao) / 100;
            retido += parte;
            _pagar(id, it, ts[i].motorista, parte);
        }
        uint256 devolvido = it.total - retido; // arredondamento sempre a favor do passageiro
        saldoDe[it.passageiro] += devolvido;
        emit Devolucao(id, it.passageiro, devolvido);
        emit Cancelado(id, solicitante, retencao);
    }

    /// Procura no itinerário um trecho dessa carona dirigido por esse motorista; devolve a saída dele.
    function _trechoDaCarona(bytes32 id, bytes32 carona, address motorista) internal view returns (bool, uint64) {
        Trecho[] storage ts = _trechos[id];
        for (uint256 i = 0; i < ts.length; i++) {
            if (ts[i].carona == carona && ts[i].motorista == motorista) return (true, ts[i].saida);
        }
        return (false, 0);
    }

    /// Quem está do outro lado do trecho: passageiro <-> motorista. Reverte se `quem` não viajou nele.
    function _contraparte(bytes32 id, uint256 indiceTrecho, address quem) internal view returns (address) {
        require(indiceTrecho < _trechos[id].length, "trecho inexistente");
        address motorista = _trechos[id][indiceTrecho].motorista;
        address passageiro = itinerarios[id].passageiro;
        if (quem == passageiro) return motorista;
        if (quem == motorista) return passageiro;
        revert("nao participou deste trecho");
    }

    function _marcarUnico(bytes32 chave) internal {
        require(!_jaRegistrado[chave], "registro ja feito para este trecho");
        _jaRegistrado[chave] = true;
    }

    function _ocorrencia(bytes32 id, address autor, address alvo, TipoOcorrencia tipo, string memory descricao) internal {
        _ocorrencias[alvo].push(Ocorrencia(id, autor, tipo, descricao, uint64(block.timestamp)));
        emit OcorrenciaRegistrada(id, autor, alvo, tipo, descricao);
    }
}
